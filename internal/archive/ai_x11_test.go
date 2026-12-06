package archive

import (
	"fmt"
	"strings"
	"testing"

	"bfserver/internal/packets"
)

// aiJSON returns an AI with n actions, the first one with the given own conditions.
func aiJSON(n int, self string) string {
	var acts []string
	for i := 1; i <= n; i++ {
		s := ""
		if i == 1 {
			s = self
		}
		acts = append(acts, fmt.Sprintf(`{"priority":%d,"percent":100,"act_target":2,"search_term":"random",`+
			`"self_conditions":[%s],"party_conditions":[],"action":{"type":"attack","flag_changes":[],`+
			`"unknown_bool":true,"unknown_int_1":0,"unknown_int_2":0}}`, i, s))
	}
	return `{"id":86000001,"name":"trial","actions":[` + strings.Join(acts, ",") + `]}`
}

// TestX11AiFormat checks extension X11. A condition with several parameters
// ("turn_act:2,4") is read, passes the forge and goes as is to the client; an AI of today
// encodes as before.
func TestX11AiFormat(t *testing.T) {
	h := &ForgeHooks{}
	var ai packets.AiRecord
	if p := readStrict(h, aiJSON(1, `{"type":"turn_act","parameter":"2,4"},{"type":"flg_tmp_cntup_under","parameter":"1,2"},{"type":"skill","parameter":3}`), &ai); p != nil {
		t.Fatalf("read: %s", *p)
	}
	if p := forgeAiProblem(&ai); p != nil {
		t.Fatalf("forge: %s", *p)
	}
	if got, want := encodeAIConditions(&ai.Actions[0]),
		"0:non:non:non@0:non:non:non@0:non:non:non@0:non:non:non@#turn_act:2,4@flg_tmp_cntup_under:1,2@skill:3@non:0@non:0@"; got != want {
		t.Errorf("conditions %q, want %q", got, want)
	}
	// Today: bare numbers, same string as the C++.
	if p := readStrict(h, aiJSON(1, `{"type":"hp_pr_under","parameter":50}`), &ai); p != nil {
		t.Fatalf("read: %s", *p)
	}
	if got, want := encodeAIConditions(&ai.Actions[0]),
		"0:non:non:non@0:non:non:non@0:non:non:non@0:non:non:non@#hp_pr_under:50@non:0@non:0@non:0@non:0@"; got != want {
		t.Errorf("conditions %q, want %q", got, want)
	}
	// A parameter that would break the string is rejected right at reading.
	if p := readStrict(h, aiJSON(1, `{"type":"turn_act","parameter":"2@4"}`), &ai); p == nil {
		t.Error("parameter \"2@4\" accepted")
	}
}

// TestX11AiActionCap checks that the forge takes up to 72 actions (the longest AI of the
// 2017 client table), not 73.
func TestX11AiActionCap(t *testing.T) {
	h := &ForgeHooks{}
	for n, ok := range map[int]bool{64: true, 65: true, 72: true, 73: false} {
		var ai packets.AiRecord
		if p := readStrict(h, aiJSON(n, ""), &ai); p != nil {
			t.Fatalf("%d actions, read: %s", n, *p)
		}
		p := forgeAiProblem(&ai)
		if (p == nil) != ok {
			t.Errorf("%d actions: problem %v, want accepted=%v", n, p, ok)
		}
		if p != nil && *p != "AI 86000001 must have from 1 to 72 actions." {
			t.Errorf("message %q", *p)
		}
	}
}
