package http_test

import (
	"os"
	"regexp"
	"testing"
)

// The Skills page links to these files on GitHub: a renamed one would be a dead
// link there.
func TestSkillsPageListsWhatExists(t *testing.T) {
	src, err := os.ReadFile("../../../../web-ui/src/shared/constants/skills.js")
	if err != nil {
		t.Skip("no dashboard source here")
	}
	listed := map[string]bool{}
	for _, m := range regexp.MustCompile(`id: "([^"]+)"`).FindAllSubmatch(src, -1) {
		id := string(m[1])
		listed[id] = true
		if _, err := os.Stat("../../../../skills/" + id + "/SKILL.md"); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
	dirs, _ := os.ReadDir("../../../../skills")
	for _, d := range dirs {
		if d.IsDir() && !listed[d.Name()] {
			t.Errorf("%s is not on the page", d.Name())
		}
	}
}
