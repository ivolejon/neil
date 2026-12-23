package store

import (
	"fmt"
	"time"
)

type Identity struct {
	Slot       string `json:"slot"`
	Account    string `json:"account"`
	Generation int    `json:"generation"`
	Status     string `json:"status"`
	CreatedAt  string `json:"createdAt"`
	RetiredAt  string `json:"retiredAt,omitempty"`
}

func ReadIdentities(dir string) ([]Identity, error) {
	return ReadJSONL[Identity](RunPaths(dir).Identities)
}

func LatestIdentityRecords(records []Identity) map[string]Identity {
	latest := make(map[string]Identity)
	for _, r := range records {
		current, ok := latest[r.Slot]
		if !ok || r.Generation > current.Generation || (r.Generation == current.Generation && r.Account == current.Account) {
			latest[r.Slot] = r
		}
	}
	return latest
}

func GetIdentity(dir, slot string) (*Identity, error) {
	records, err := ReadIdentities(dir)
	if err != nil {
		return nil, err
	}
	if id, ok := LatestIdentityRecords(records)[slot]; ok {
		return &id, nil
	}
	return nil, nil
}

func OnboardGeneration(dir, slot string, generation int) (string, error) {
	account := fmt.Sprintf("%s-g%d", slot, generation)
	if err := WithLock(dir, "lifecycle", func() error {
		id := Identity{Slot: slot, Account: account, Generation: generation, Status: "active", CreatedAt: timestamp(time.Now())}
		if err := AppendJSONL(RunPaths(dir).Identities, id); err != nil {
			return err
		}
		_, err := AppendNote(dir, Note{Type: "ONBOARD", Slot: slot, Account: account, Text: account + " is onboard."})
		return err
	}); err != nil {
		return "", err
	}
	return account, nil
}

func RetireGeneration(dir, slot, account, reason string) (bool, Note, error) {
	var already bool
	var note Note
	err := WithLock(dir, "lifecycle", func() error {
		current, err := GetIdentity(dir, slot)
		if err != nil {
			return err
		}
		if current == nil || current.Account != account {
			return fmt.Errorf("identity %s is not the current identity for %s", account, slot)
		}
		if current.Status == "retired" {
			already = true
			return nil
		}
		if len(reason) > 1024*1024 {
			return fmt.Errorf("detail is larger than 1 MiB")
		}
		current.Status = "retired"
		current.RetiredAt = timestamp(time.Now())
		if err := AppendJSONL(RunPaths(dir).Identities, current); err != nil {
			return err
		}
		note, err = AppendNote(dir, Note{Type: "RETIRE", Slot: slot, Account: account, Text: account + " is retiring.", Detail: reason})
		return err
	})
	return already, note, err
}
