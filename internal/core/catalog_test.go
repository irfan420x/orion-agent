package core

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/skills"
)

func checkSkillDiscovery(t *testing.T) {
	var list []skills.Skill
	for i := 0; i < 67; i++ {
		list = append(list, skills.Skill{Name: fmt.Sprintf("workflow-%02d", i), Description: fmt.Sprintf("metadata-%02d", i), Content: fmt.Sprintf("PRIVATE-%02d", i)})
	}
	agent, prov := skillTestAgentWith(t, list...)
	section := agent.skillSection()
	t.Logf("67 entries: %d tokens", model.CountTokens(section))
	if strings.Contains(section, "workflow-") || strings.Contains(section, "metadata-") || model.CountTokens(section) > 150 {
		t.Fatal(section)
	}
	prov.chatFn = func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		last := req.Messages[len(req.Messages)-1].Content
		switch call {
		case 1:
			return toolCallResponse("a", "skill", `{"action":"list","name":"*","offset":60}`), nil
		case 2:
			if !strings.Contains(last, "Next offset=66") || strings.Contains(last, "PRIVATE") {
				t.Error(last)
			}
			return toolCallResponse("b", "skill", `{"action":"search","name":"METADATA-66 workflow"}`), nil
		case 3:
			if !strings.Contains(last, "workflow-66") || strings.Contains(last, "PRIVATE") {
				t.Error(last)
			}
			if _, active := agent.activeSkillState(); active {
				t.Error("search activated skill")
			}
			return toolCallResponse("c", "skill", `{"name":"workflow-66"}`), nil
		case 4:
			if !strings.Contains(last, "PRIVATE-66") || strings.Contains(last, "PRIVATE-65") {
				t.Error(last)
			}
		case 5:
			for _, m := range req.Messages {
				if strings.Contains(m.Content, "PRIVATE-") || strings.Contains(m.Content, "metadata-65") {
					t.Errorf("past skill replayed: %s", m.Content)
				}
			}
		}
		return textResponse("done"), nil
	}
	for _, msg := range []string{"use a workflow", "different task"} {
		if out, err := agent.Run(context.Background(), msg); err != nil || out != "done" {
			t.Fatal(out, err)
		}
	}
}
