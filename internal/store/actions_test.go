package store

import (
	"strings"
	"testing"
)

func mustAgentPrincipal(t *testing.T, id string) Principal {
	t.Helper()
	p, err := AgentPrincipal(id)
	if err != nil {
		t.Fatalf("AgentPrincipal(%q): %v", id, err)
	}
	return p
}

func mustSkillPrincipal(t *testing.T, name string) Principal {
	t.Helper()
	p, err := SkillPrincipal(name)
	if err != nil {
		t.Fatalf("SkillPrincipal(%q): %v", name, err)
	}
	return p
}

func TestPrincipals(t *testing.T) {
	if _, err := AgentPrincipal("agent-1"); err != nil {
		t.Fatalf("valid agent principal rejected: %v", err)
	}
	for _, bad := range []string{"", "agent-0", "agent-x", "system", "skill:x", "agent-1 ", "worker-1"} {
		if _, err := AgentPrincipal(bad); err == nil {
			t.Fatalf("AgentPrincipal(%q) accepted", bad)
		}
	}
	if p, err := SkillPrincipal("board-helper"); err != nil || p.Actor.Kind != "skill" || p.Actor.ID != "skill:board-helper" {
		t.Fatalf("SkillPrincipal valid = %+v, %v", p, err)
	}
	for _, bad := range []string{"", "agent-1", "system", "skill:x", "Bad", "a b"} {
		p, err := SkillPrincipal(bad)
		if err == nil {
			t.Fatalf("SkillPrincipal(%q) accepted as %+v", bad, p)
		}
		if len(err.Error()) > 200 {
			t.Fatalf("principal error too long: %d", len(err.Error()))
		}
	}
	sys := SystemPrincipal()
	if sys.Actor.Kind != "system" || sys.Actor.ID != "system" {
		t.Fatalf("SystemPrincipal = %+v", sys.Actor)
	}
}

func TestParseActionLine(t *testing.T) {
	a, err := ParseActionLine([]byte(`{"action":"log","level":"INFO","message":"hello"}`))
	if err != nil {
		t.Fatalf("valid action rejected: %v", err)
	}
	if a.Action != "log" || a.Level != "INFO" || a.Message != "hello" {
		t.Fatalf("unexpected parse result: %+v", a)
	}

	for _, bad := range []string{
		``,
		`   `,
		`null`,
		`[]`,
		`"text"`,
		`123`,
		`{"action":"log"`,
		`{"action":"log"} {}`,
		`{"action":"log"} trailing`,
		`{"unknown":"x"}`,
		`{"action":"retire","actor":{"kind":"agent","id":"agent-1"},"reason":"x"}`,
		`{"action":"board_note","slot":"agent-1","text":"x"}`,
		`{"action":"board_note","account":"agent-1","text":"x"}`,
		`{"action":"message","from":"agent-1","to":"team","text":"x"}`,
		`{"action":"message","as":"agent-1","to":"team","text":"x"}`,
		`{"action":"log","level":3,"message":"x"}`,
	} {
		_, err := ParseActionLine([]byte(bad))
		if err == nil {
			t.Fatalf("ParseActionLine accepted %q", bad)
		}
		if len(err.Error()) > 200 {
			t.Fatalf("error too long for %q: %d", bad, len(err.Error()))
		}
	}

	huge := []byte(`{"action":"log","message":"` + strings.Repeat("a", MaxActionLineBytes) + `"}`)
	if _, err := ParseActionLine(huge); err == nil {
		t.Fatal("oversized action line accepted")
	}

	invalidUTF8 := append([]byte(`{"action":"log","message":"`), 0xff, '"', '}')
	if _, err := ParseActionLine(invalidUTF8); err == nil {
		t.Fatal("invalid UTF-8 accepted")
	}
}

func TestParseActions(t *testing.T) {
	data := []byte("\n{\"action\":\"log\",\"message\":\"one\"}\n\n  {\"action\":\"log\",\"message\":\"two\"}  \n")
	actions, err := ParseActions(data)
	if err != nil {
		t.Fatalf("ParseActions: %v", err)
	}
	if len(actions) != 2 || actions[0].Message != "one" || actions[1].Message != "two" {
		t.Fatalf("unexpected actions: %+v", actions)
	}

	empty, err := ParseActions([]byte("\n \n\t\n"))
	if err != nil || len(empty) != 0 {
		t.Fatalf("blank payload = %v, %v", empty, err)
	}

	var b strings.Builder
	for i := 0; i < MaxActionsPerPayload; i++ {
		b.WriteString(`{"action":"log","message":"x"}` + "\n")
	}
	actions, err = ParseActions([]byte(b.String()))
	if err != nil || len(actions) != MaxActionsPerPayload {
		t.Fatalf("max actions payload = %d, %v", len(actions), err)
	}
	b.WriteString(`{"action":"log","message":"x"}` + "\n")
	if _, err := ParseActions([]byte(b.String())); err == nil {
		t.Fatal("too many actions accepted")
	}

	if _, err := ParseActions([]byte("{\"action\":\"log\",\"message\":\"ok\"}\n{\"action\":\"nope\"\n")); err == nil {
		t.Fatal("invalid line in payload accepted")
	}
}

func TestValidateActionBoardNote(t *testing.T) {
	p := mustSkillPrincipal(t, "scribe")
	valid := []string{
		`{"action":" BOARD_NOTE ","noteType":" fact ","text":"uses Go | evidence=go test"}`,
		`{"action":"board_note","noteType":"observed","text":"checked | evidence=tests"}`,
		`{"action":"board_note","noteType":"claim","text":"build store | evidence=plan"}`,
		`{"action":"board_note","noteType":"fail","text":"approach rejected | evidence=unit test"}`,
		`{"action":"board_note","noteType":"patch_summary","text":"files=a | idea=b | evidence=c"}`,
		`{"action":"board_note","noteType":"suggestion","text":"change=a | evidence=b","detail":"line1\nline2","delegation":"events"}`,
	}
	for _, raw := range valid {
		a, err := ParseActionLine([]byte(raw))
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		got, err := p.ValidateAction(a)
		if err != nil {
			t.Fatalf("validate %s: %v", raw, err)
		}
		if got.Action != "board_note" || got.NoteType != strings.ToUpper(got.NoteType) {
			t.Fatalf("not normalized: %+v", got)
		}
	}

	invalid := []string{
		`{"action":"board_note","text":"x | evidence=y"}`,
		`{"action":"board_note","noteType":"onboard","text":"agent-1 is onboard"}`,
		`{"action":"board_note","noteType":"retire","text":"done"}`,
		`{"action":"board_note","noteType":"fact","text":""}`,
		`{"action":"board_note","noteType":"patch_summary","text":"files=a | idea=b"}`,
		`{"action":"board_note","noteType":"fact","text":"` + strings.Repeat("f", 101) + `"}`,
		`{"action":"board_note","noteType":"fact","text":"two\nlines | evidence=y"}`,
		`{"action":"board_note","noteType":"fact","text":"has\u0000nul | evidence=y"}`,
		`{"action":"board_note","noteType":"fact","text":"ok | evidence=y","detail":"has\u0000nul"}`,
		`{"action":"board_note","noteType":"fact","text":"ok | evidence=y","detail":"` + strings.Repeat("d", MaxActionDetailBytes+1) + `"}`,
		`{"action":"board_note","noteType":"fact","text":"ok | evidence=y","delegation":"` + strings.Repeat("d", 101) + `"}`,
		`{"action":"board_note","noteType":"fact","text":"ok | evidence=y","to":"team"}`,
		`{"action":"board_note","noteType":"fact","text":"ok | evidence=y","level":"info"}`,
	}
	for _, raw := range invalid {
		a, err := ParseActionLine([]byte(raw))
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		if got, err := p.ValidateAction(a); err == nil {
			t.Fatalf("invalid board_note accepted: %+v", got)
		}
	}
}

func TestValidateActionMessage(t *testing.T) {
	agent := mustAgentPrincipal(t, "agent-1")
	skill := mustSkillPrincipal(t, "messenger")

	for _, raw := range []string{
		`{"action":"message","to":"team","text":"hello"}`,
		`{"action":"message","to":"agent-2","text":"hello"}`,
	} {
		a, _ := ParseActionLine([]byte(raw))
		if got, err := agent.ValidateAction(a); err != nil || got.Action != "message" {
			t.Fatalf("agent message %s = %+v, %v", raw, got, err)
		}
		if got, err := skill.ValidateAction(a); err != nil || got.Action != "message" {
			t.Fatalf("skill message %s = %+v, %v", raw, got, err)
		}
	}

	invalid := []string{
		`{"action":"message","to":"","text":"hello"}`,
		`{"action":"message","to":"agent-x","text":"hello"}`,
		`{"action":"message","to":"skill:x","text":"hello"}`,
		`{"action":"message","to":"team","text":""}`,
		`{"action":"message","to":"team","text":"   "}`,
		`{"action":"message","to":"team","text":"line1\nline2"}`,
		`{"action":"message","to":"team","text":"line1\u0000line2"}`,
		`{"action":"message","to":"team","text":"` + strings.Repeat("m", 4001) + `"}`,
		`{"action":"message","to":"team","text":"ok","noteType":"fact"}`,
		`{"action":"message","to":"team","text":"ok","agent":"agent-1"}`,
		`{"action":"message","to":"team","text":"ok","task":"x"}`,
	}
	for _, raw := range invalid {
		a, _ := ParseActionLine([]byte(raw))
		if got, err := agent.ValidateAction(a); err == nil {
			t.Fatalf("invalid message accepted: %+v", got)
		}
	}
}

func TestValidateActionRecruitLogUnknown(t *testing.T) {
	skill := mustSkillPrincipal(t, "scout")
	agent := mustAgentPrincipal(t, "agent-1")

	a := Action{Action: " recruit ", Task: "write tests"}
	got, err := skill.ValidateAction(a)
	if err != nil || got.Action != "recruit" || got.Task != "write tests" {
		t.Fatalf("recruit = %+v, %v", got, err)
	}
	for _, task := range []string{"", "   ", strings.Repeat("t", MaxRecruitTaskBytes+1), "bad\x00task"} {
		if _, err := skill.ValidateAction(Action{Action: "recruit", Task: task}); err == nil {
			t.Fatalf("invalid recruit task accepted: len=%d", len(task))
		}
	}
	if _, err := skill.ValidateAction(Action{Action: "recruit", Task: "ok", To: "team"}); err == nil {
		t.Fatal("recruit with irrelevant field accepted")
	}

	for _, raw := range []string{
		`{"action":"log","message":"hello"}`,
		`{"action":"log","level":"DEBUG","message":"hello"}`,
		`{"action":"log","level":"warn","message":"hello"}`,
		`{"action":"log","level":"error","message":"hello"}`,
	} {
		a, _ := ParseActionLine([]byte(raw))
		got, err := agent.ValidateAction(a)
		if err != nil {
			t.Fatalf("valid log %s: %v", raw, err)
		}
		if got.Level == "" {
			t.Fatalf("log level not normalized/defaulted: %+v", got)
		}
	}
	defaulted, err := agent.ValidateAction(Action{Action: "log", Message: "hello"})
	if err != nil || defaulted.Level != "info" {
		t.Fatalf("default log level = %+v, %v", defaulted, err)
	}
	for _, bad := range []Action{
		{Action: "log", Message: ""},
		{Action: "log", Message: "   "},
		{Action: "log", Level: "trace", Message: "x"},
		{Action: "log", Message: "a\nb"},
		{Action: "log", Message: "a\rb"},
		{Action: "log", Message: "a\x00b"},
		{Action: "log", Message: strings.Repeat("m", 513)},
		{Action: "log", Message: "ok", Agent: "agent-1"},
	} {
		if _, err := agent.ValidateAction(bad); err == nil {
			t.Fatalf("invalid log accepted: %+v", bad)
		}
	}

	for _, a := range []Action{{}, {Action: "dance"}, {Action: " ", Message: "x"}} {
		if _, err := agent.ValidateAction(a); err == nil {
			t.Fatalf("bad action kind accepted: %+v", a)
		}
	}
}

func TestValidateActionRetireIdentitySafety(t *testing.T) {
	agent := mustAgentPrincipal(t, "agent-1")
	skill := mustSkillPrincipal(t, "helper")
	system := SystemPrincipal()

	for _, p := range []Principal{skill, system} {
		a := Action{Action: "retire", Reason: "done", Agent: p.Actor.ID}
		_, err := p.ValidateAction(a)
		if err == nil || err.Error() != "skill/system cannot change agent identity" {
			t.Fatalf("non-agent retire = %v", err)
		}
		// Even an explicit agent target must not bypass the identity rule.
		_, err = p.ValidateAction(Action{Action: "retire", Reason: "done", Agent: "agent-1"})
		if err == nil || err.Error() != "skill/system cannot change agent identity" {
			t.Fatalf("skill retire targeting agent = %v", err)
		}
	}

	got, err := agent.ValidateAction(Action{Action: "retire", Reason: "handover complete"})
	if err != nil || got.Action != "retire" {
		t.Fatalf("self retire without agent field = %+v, %v", got, err)
	}
	got, err = agent.ValidateAction(Action{Action: "retire", Reason: "handover complete", Agent: "agent-1"})
	if err != nil || got.Agent != "agent-1" {
		t.Fatalf("self retire = %+v, %v", got, err)
	}
	for _, bad := range []Action{
		{Action: "retire", Reason: "x", Agent: "agent-2"},
		{Action: "retire", Reason: "x", Agent: "agent-99"},
		{Action: "retire", Reason: ""},
		{Action: "retire", Reason: "   "},
		{Action: "retire", Reason: strings.Repeat("r", 1025)},
		{Action: "retire", Reason: "bad\x00reason"},
		{Action: "retire", Reason: "x", Task: "t"},
	} {
		if got, err := agent.ValidateAction(bad); err == nil {
			t.Fatalf("invalid retire accepted: %+v", got)
		}
	}
}

func TestValidateActionStopTurn(t *testing.T) {
	agent := mustAgentPrincipal(t, "agent-1")
	skill := mustSkillPrincipal(t, "controller")
	system := SystemPrincipal()

	for _, p := range []Principal{agent, skill, system} {
		got, err := p.ValidateAction(Action{Action: " stop_turn ", Agent: "agent-2", Reason: "budget"})
		if p.Actor.Kind == "agent" {
			if err == nil {
				t.Fatalf("agent stopped another agent: %+v", got)
			}
			continue
		}
		if err != nil || got.Action != "stop_turn" || got.Agent != "agent-2" {
			t.Fatalf("%s stop_turn = %+v, %v", p.Actor.Kind, got, err)
		}
	}

	if got, err := agent.ValidateAction(Action{Action: "stop_turn"}); err != nil || got.Action != "stop_turn" {
		t.Fatalf("agent self stop_turn without agent = %+v, %v", got, err)
	}
	if got, err := agent.ValidateAction(Action{Action: "stop_turn", Agent: "agent-1"}); err != nil || got.Agent != "agent-1" {
		t.Fatalf("agent self stop_turn = %+v, %v", got, err)
	}
	for _, p := range []Principal{skill, system} {
		for _, bad := range []Action{
			{Action: "stop_turn"},
			{Action: "stop_turn", Agent: "team"},
			{Action: "stop_turn", Agent: "agent-x"},
			{Action: "stop_turn", Agent: "agent-1", Reason: strings.Repeat("r", 513)},
			{Action: "stop_turn", Agent: "agent-1", Reason: "two\nlines"},
			{Action: "stop_turn", Agent: "agent-1", Task: "x"},
		} {
			if got, err := p.ValidateAction(bad); err == nil {
				t.Fatalf("%s invalid stop_turn accepted: %+v", p.Actor.Kind, got)
			}
		}
	}
	if _, err := agent.ValidateAction(Action{Action: "stop_turn", Reason: "two\nlines"}); err == nil {
		t.Fatal("agent stop_turn with control reason accepted")
	}
}

func TestValidateActionInvalidPrincipal(t *testing.T) {
	badPrincipals := []Principal{
		{},
		{Actor: Actor{Kind: "agent", ID: "skill:agent-1"}},
		{Actor: Actor{Kind: "agent", ID: "bad"}},
		{Actor: Actor{Kind: "skill", ID: "agent-1"}},
		{Actor: Actor{Kind: "system", ID: "agent-1"}},
		{Actor: Actor{Kind: "other", ID: "system"}},
	}
	for _, p := range badPrincipals {
		if _, err := p.ValidateAction(Action{Action: "log", Message: "x"}); err == nil {
			t.Fatalf("invalid principal accepted: %+v", p)
		}
	}
}

func TestValidateActionErrorsAreBoundedAndDoNotEchoText(t *testing.T) {
	agent := mustAgentPrincipal(t, "agent-1")
	skill := mustSkillPrincipal(t, "helper")
	const sentinel = "SECRET_USER_TEXT_SHOULD_NOT_ECHO"
	cases := []struct {
		p Principal
		a Action
	}{
		{agent, Action{Action: "board_note", NoteType: "fact", Text: "uses " + sentinel + " | evidence=tbd" + strings.Repeat("x", 300)}},
		{agent, Action{Action: "board_note", NoteType: "fact", Text: sentinel + "\n" + sentinel}},
		{agent, Action{Action: "board_note", NoteType: "fact", Text: "uses " + sentinel + " | evidence=" + strings.Repeat("y", 300)}},
		{agent, Action{Action: "message", To: "bad-" + sentinel, Text: "x"}},
		{agent, Action{Action: "message", To: "team", Text: strings.Repeat(sentinel, 300)}},
		{agent, Action{Action: "recruit", Task: sentinel + strings.Repeat("x", 5000)}},
		{agent, Action{Action: "retire", Reason: sentinel + "\x00"}},
		{agent, Action{Action: "retire", Reason: strings.Repeat(sentinel, 100)}},
		{agent, Action{Action: "retire", Reason: "x", Agent: sentinel}},
		{skill, Action{Action: "retire", Reason: sentinel}},
		{skill, Action{Action: "stop_turn", Agent: sentinel}},
		{agent, Action{Action: "log", Level: sentinel, Message: "x"}},
		{agent, Action{Action: "log", Message: sentinel + "\x00" + sentinel}},
		{agent, Action{Action: "log", Message: strings.Repeat(sentinel, 100)}},
		{agent, Action{Action: "unknown_" + sentinel}},
		{agent, Action{Action: "log", Message: "x", Task: sentinel}},
	}
	for _, tc := range cases {
		_, err := tc.p.ValidateAction(tc.a)
		if err == nil {
			t.Fatalf("expected rejection for %+v", tc.a)
		}
		if len(err.Error()) > 200 {
			t.Fatalf("error not bounded (%d): %q", len(err.Error()), err.Error())
		}
		if strings.Contains(err.Error(), sentinel) {
			t.Fatalf("error echoed user text: %q", err.Error())
		}
	}

	for _, raw := range []string{
		`{"action":"log","` + sentinel + `":"x"}`,
		`{"action":"log","message":` + sentinel + `}`,
	} {
		_, err := ParseActionLine([]byte(raw))
		if err == nil {
			t.Fatalf("expected parse rejection for %s", raw)
		}
		if len(err.Error()) > 200 || strings.Contains(err.Error(), sentinel) {
			t.Fatalf("parse error leaked text: %q", err.Error())
		}
	}
}
