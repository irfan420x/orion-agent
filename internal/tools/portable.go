package tools

import (
	"fmt"
	"runtime"

	"github.com/irfan/orion/internal/permissions"
)

// A positive list keeps new Linux factories out of the preview until their
// dependencies, permissions and teardown have been reviewed on Windows.
func portableTool(name string, web bool) bool {
	switch permissions.NormalizeToolName(name) {
	case "calculator", "datetime":
		return true
	case "web_fetch", "web_search":
		return web
	}
	return false
}

func supportedTool(name string) bool {
	return runtime.GOOS != "windows" || portableTool(name, true)
}

// PortableRegistry constructs only the selected factories. In particular,
// a disabled factory never gets to inspect the host or start helpers.
func PortableRegistry(web bool) (*Registry, error) {
	reg := NewRegistry()
	for _, e := range registeredFactories() {
		if !portableTool(e.name, web) {
			continue
		}
		t, err := e.factory(ToolDeps{})
		if err != nil {
			return nil, fmt.Errorf("tools: factory %q: %w", e.name, err)
		}
		if isNilTool(t) || permissions.NormalizeToolName(t.Name()) != e.name {
			return nil, fmt.Errorf("tools: invalid portable factory %q", e.name)
		}
		if err := reg.Register(t); err != nil {
			return nil, err
		}
	}
	return reg, nil
}
