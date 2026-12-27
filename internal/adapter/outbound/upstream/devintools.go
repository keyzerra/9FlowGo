package upstream

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
)

// DevinToolsCommand is the subcommand Devin CLI starts to learn about the
// client's tools (CLIENT_TOOLS_MCP_SCRIPT of the original).
const DevinToolsCommand = "devin-client-tools"

// ServeDevinTools is an MCP server on stdio. It lists the tools of the client;
// a call is answered with the result the client sent along, or a notice that
// it is still to come: the gateway hands the call to the client meanwhile.
func ServeDevinTools(in io.Reader, out, log io.Writer) error {
	tools := json.RawMessage(os.Getenv("DEVIN_MCP_TOOLS"))
	if !json.Valid(tools) {
		tools = json.RawMessage("[]")
	}
	results := map[string]string{}
	_ = json.Unmarshal([]byte(os.Getenv("DEVIN_MCP_RESULTS")), &results)

	r := bufio.NewReader(in)
	for {
		line, err := r.ReadBytes('\n')
		var m struct {
			ID     json.RawMessage `json:"id,omitempty"`
			Method string          `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if json.Unmarshal(line, &m) == nil {
			var result any
			switch m.Method {
			case "initialize":
				result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}},
					"serverInfo": map[string]any{"name": "clientTools", "version": "1.0"}}
			case "tools/list":
				result = map[string]any{"tools": tools}
			case "tools/call":
				text, seeded := results[m.Params.Name]
				if !seeded {
					text = "(awaiting client tool_result)"
				}
				fmt.Fprintf(log, "[client-tools] tool_call name=%s seeded=%t\n", m.Params.Name, seeded)
				result = map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
			}
			if result != nil {
				reply := map[string]any{"jsonrpc": "2.0", "result": result}
				if len(m.ID) > 0 {
					reply["id"] = m.ID
				}
				if _, err := out.Write(append(marshalRaw(reply), '\n')); err != nil {
					return err
				}
			}
		}
		if err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
	}
}
