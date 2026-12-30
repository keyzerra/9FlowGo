package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/keyzerra/9FlowGo/internal/application/doctor"
)

func TestPrintFindings(t *testing.T) {
	all := []doctor.Finding{
		{Area: "Program", Level: doctor.OK, Text: "Version 1"},
		{Area: "Accounts", Level: doctor.Problem, Text: "x was\x1b[31m refused", Fix: "Sign in again."},
	}
	var plainText, asJSON, menu bytes.Buffer
	if err := PrintFindings(&plainText, all, false, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ok       Version 1", "problem  x was[31m refused", "-> Sign in again.", "1 problem and 0 warnings."} {
		if !strings.Contains(plainText.String(), want) {
			t.Errorf("no %q in:\n%s", want, plainText.String())
		}
	}
	if strings.Contains(plainText.String(), "\x1b") {
		t.Error("control characters without a terminal")
	}

	var got struct {
		Worst    string
		Findings []struct{ Level, Fix string }
	}
	if err := PrintFindings(&asJSON, all, true, true); err != nil || json.Unmarshal(asJSON.Bytes(), &got) != nil || got.Worst != "problem" || len(got.Findings) != 2 {
		t.Errorf("%v %s", err, asJSON.String())
	}

	Findings(NewPlainUI(strings.NewReader(""), &menu), all)
	if m := menu.String(); strings.Contains(m, "Version 1") || !strings.Contains(m, "refused") || !strings.Contains(m, "Sign in again.") {
		t.Errorf("the menu shows only what needs attention:\n%s", m)
	}
	menu.Reset()
	Findings(NewPlainUI(strings.NewReader(""), &menu), all[:1])
	if !strings.Contains(menu.String(), "No problems found.") {
		t.Error(menu.String())
	}
}
