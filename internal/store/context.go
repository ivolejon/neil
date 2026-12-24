package store

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

type Cursor struct {
	BoardSeq   int `json:"boardSeq"`
	MessageSeq int `json:"messageSeq"`
}

func cursorPath(dir, slot string) (string, error) {
	if slot == "" || strings.ContainsAny(slot, "/\\\x00") {
		return "", fmt.Errorf("invalid cursor identity %q", slot)
	}
	return filepath.Join(RunPaths(dir).Cursors, slot+".json"), nil
}

func ReadCursor(dir, slot string) (Cursor, error) {
	path, err := cursorPath(dir, slot)
	if err != nil {
		return Cursor{}, err
	}
	data, err := readOptional(path)
	var cursor Cursor
	if err == nil && data != nil {
		err = json.Unmarshal(data, &cursor)
		if err != nil {
			err = fmt.Errorf("read cursor %s: %w", path, err)
		}
	}
	return cursor, err
}

func WriteCursor(dir, slot string, cursor Cursor) error {
	path, err := cursorPath(dir, slot)
	if err != nil {
		return err
	}
	data, err := json.Marshal(cursor)
	if err != nil {
		return err
	}
	return AtomicWrite(path, append(data, '\n'))
}

type Message struct {
	Seq         int    `json:"seq"`
	ID          string `json:"id"`
	From        string `json:"from"`
	FromAccount string `json:"fromAccount"`
	To          string `json:"to"`
	Text        string `json:"text"`
	CreatedAt   string `json:"createdAt"`
}

func MessageVisibleTo(msg Message, slot, account string) bool {
	return (msg.To == slot || msg.To == "team") && msg.FromAccount != account
}

func ReadMessages(dir string) ([]Message, error) {
	return ReadJSONL[Message](RunPaths(dir).Messages)
}

// AppendAgentMessage validates user-selected recipients and serializes the
// send with onboarding and retirement. Internal review notices use the
// existing AppendMessage path so review of a retired author is still possible.
func AppendAgentMessage(dir, from, to, text string) (Message, error) {
	var message Message
	err := WithLock(dir, "lifecycle", func() error {
		if err := activeAgent(dir, from); err != nil {
			return err
		}
		if to != "team" {
			if err := activeAgent(dir, to); err != nil {
				return fmt.Errorf("cannot send to %q: %w", to, err)
			}
		}
		var err error
		message, err = AppendMessage(dir, Message{From: from, FromAccount: from, To: to, Text: text})
		return err
	})
	return message, err
}

func AppendMessage(dir string, msg Message) (Message, error) {
	text := strings.TrimSpace(msg.Text)
	switch {
	case text == "":
		return Message{}, fmt.Errorf("message text must not be empty")
	case utf16Len(msg.Text) > 4000:
		return Message{}, fmt.Errorf("message text must be at most 4000 characters")
	case strings.ContainsRune(msg.Text, 0):
		return Message{}, fmt.Errorf("message text must not contain NUL")
	case msg.To == "":
		return Message{}, fmt.Errorf("message recipient is required")
	}
	msg.Text = text
	if err := WithLock(dir, "messages", func() error {
		entries, err := ReadMessages(dir)
		if err != nil {
			return err
		}
		msg.Seq = 1
		if len(entries) != 0 {
			msg.Seq = entries[len(entries)-1].Seq + 1
		}
		msg.ID = fmt.Sprintf("M%d", msg.Seq)
		msg.CreatedAt = timestamp(time.Now())
		if err := AppendJSONL(RunPaths(dir).Messages, msg); err != nil {
			return err
		}
		if actor, ok := ActorFromIdentity(msg.From, msg.FromAccount); ok {
			if _, err := AppendEvent(dir, actor, "message.sent", map[string]any{"messageId": msg.ID, "to": msg.To}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return Message{}, err
	}
	return msg, nil
}

// MessageReceipt records either a delivery into an agent's turn prompt or an
// explicit acknowledgement by that agent. Both logs are append-only.
type MessageReceipt struct {
	Seq       int    `json:"seq"`
	MessageID string `json:"messageId"`
	Account   string `json:"account"`
	CreatedAt string `json:"createdAt"`
}

func ReadMessageDeliveries(dir string) ([]MessageReceipt, error) {
	return ReadJSONL[MessageReceipt](RunPaths(dir).MessageDeliveries)
}

func ReadMessageAcks(dir string) ([]MessageReceipt, error) {
	return ReadJSONL[MessageReceipt](RunPaths(dir).MessageAcks)
}

// RecordMessageDeliveries durably records the messages included in a turn
// prompt. Repeated deliveries of the same message to the same agent are
// ignored so replay keeps the first recorded timestamp.
func RecordMessageDeliveries(dir, account string, messages []Message) error {
	if len(messages) == 0 {
		return nil
	}
	return WithLock(dir, "messages", func() error {
		records, err := ReadMessageDeliveries(dir)
		if err != nil {
			return err
		}
		seen := make(map[string]bool, len(records))
		seq := len(records)
		for _, record := range records {
			seen[record.MessageID+"\n"+record.Account] = true
			if record.Seq > seq {
				seq = record.Seq
			}
		}
		for _, message := range messages {
			if message.ID == "" || seen[message.ID+"\n"+account] {
				continue
			}
			seq++
			record := MessageReceipt{Seq: seq, MessageID: message.ID, Account: account, CreatedAt: timestamp(time.Now())}
			if err := AppendJSONL(RunPaths(dir).MessageDeliveries, record); err != nil {
				return err
			}
			if _, err := AppendEvent(dir, SystemActor(), "message.delivered", map[string]any{"messageId": record.MessageID, "account": record.Account}); err != nil {
				return err
			}
			seen[message.ID+"\n"+account] = true
		}
		return nil
	})
}

// AckMessage records an explicit recipient acknowledgement. It requires an
// active stable recipient and accepts direct messages or team broadcasts.
// Repeating the same acknowledgement is idempotent.
func AckMessage(dir, account, messageID string) (MessageReceipt, bool, error) {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return MessageReceipt{}, false, fmt.Errorf("message ID is required")
	}
	var ack MessageReceipt
	var already bool
	err := WithLock(dir, "lifecycle", func() error {
		if err := activeAgent(dir, account); err != nil {
			return err
		}
		return WithLock(dir, "messages", func() error {
			messages, err := ReadMessages(dir)
			if err != nil {
				return err
			}
			var message *Message
			for i := range messages {
				if messages[i].ID == messageID {
					message = &messages[i]
					break
				}
			}
			if message == nil {
				return fmt.Errorf("unknown message %q; see 'neil msg inbox' for IDs", messageID)
			}
			if message.FromAccount == account {
				return fmt.Errorf("cannot acknowledge your own message %s", messageID)
			}
			if message.To != "team" && message.To != account {
				return fmt.Errorf("message %s is addressed to %s, not %s", messageID, message.To, account)
			}
			acks, err := ReadMessageAcks(dir)
			if err != nil {
				return err
			}
			seq := 0
			for _, existing := range acks {
				if existing.Seq > seq {
					seq = existing.Seq
				}
				if existing.MessageID == messageID && existing.Account == account {
					ack, already = existing, true
					return nil
				}
			}
			ack = MessageReceipt{Seq: seq + 1, MessageID: messageID, Account: account, CreatedAt: timestamp(time.Now())}
			if err := AppendJSONL(RunPaths(dir).MessageAcks, ack); err != nil {
				return err
			}
			actor := AgentActor(account)
			if err := ValidateActor(actor); err != nil {
				return err
			}
			_, err = AppendEvent(dir, actor, "message.acked", map[string]any{"messageId": messageID})
			return err
		})
	})
	return ack, already, err
}

func RenderMessages(messages []Message) string {
	if len(messages) == 0 {
		return "(no messages)"
	}
	var b strings.Builder
	for i, m := range messages {
		if i != 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "[%s %s -> %s] %s", m.ID, m.From, m.To, strings.ReplaceAll(m.Text, "\n", "\n    "))
	}
	return b.String()
}

type Snapshot struct {
	Board      []Note
	Messages   []Message
	NextCursor Cursor
}

func SnapshotForSlot(dir, slot, account string, fresh bool) (Snapshot, error) {
	cursor, err := ReadCursor(dir, slot)
	if err != nil {
		return Snapshot{}, err
	}
	entries, err := ReadJSONL[Note](RunPaths(dir).Board)
	if err != nil {
		return Snapshot{}, err
	}
	messages, err := ReadMessages(dir)
	if err != nil {
		return Snapshot{}, err
	}
	var snapshot Snapshot
	if len(entries) != 0 {
		snapshot.NextCursor.BoardSeq = entries[len(entries)-1].Seq
	}
	if len(messages) != 0 {
		snapshot.NextCursor.MessageSeq = messages[len(messages)-1].Seq
	}
	for _, n := range LiveBoardView(entries, time.Now()) {
		if (fresh || n.Seq > cursor.BoardSeq) && n.Account != account {
			snapshot.Board = append(snapshot.Board, n)
		}
	}
	for _, m := range messages {
		if m.Seq > cursor.MessageSeq && MessageVisibleTo(m, slot, account) {
			snapshot.Messages = append(snapshot.Messages, m)
		}
	}
	return snapshot, nil
}

func HasUnread(dir, slot, account string) (bool, error) {
	cursor, err := ReadCursor(dir, slot)
	if err != nil {
		return false, err
	}
	entries, err := ReadJSONL[Note](RunPaths(dir).Board)
	if err != nil {
		return false, err
	}
	now := time.Now()
	for i := len(entries) - 1; i >= 0 && entries[i].Seq > cursor.BoardSeq; i-- {
		n := entries[i]
		if n.Account != account && !claimExpired(n, now) && (n.WakeTarget == "" || n.WakeTarget == account) {
			return true, nil
		}
	}
	messages, err := ReadMessages(dir)
	if err != nil {
		return false, err
	}
	for i := len(messages) - 1; i >= 0 && messages[i].Seq > cursor.MessageSeq; i-- {
		if MessageVisibleTo(messages[i], slot, account) {
			return true, nil
		}
	}
	return false, nil
}
