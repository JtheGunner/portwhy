package render

import (
	"net/netip"
	"testing"

	"github.com/JtheGunner/portwhy/internal/detect"
	"github.com/JtheGunner/portwhy/internal/proc"
	"github.com/JtheGunner/portwhy/internal/report"
	"github.com/JtheGunner/portwhy/internal/socket"
)

func devServerReport() report.PortReport {
	return report.PortReport{
		Port: 5173,
		Findings: []report.Finding{{
			Socket:  socket.Socket{Port: 5173, Protocol: socket.TCP, Addr: netip.MustParseAddr("127.0.0.1"), State: socket.Listen, PID: 4711},
			Process: &proc.Process{PID: 4711, PPID: 1, Name: "node", Cmdline: []string{"node", "node_modules/.bin/vite"}, User: "dev", Cwd: "/srv/shop"},
			Explanation: detect.Explanation{
				Source:          detect.SourceProcess,
				Title:           `Vite "shop"`,
				TitleNamesCause: true,
				Details: []detect.Detail{
					{Key: "Command", Value: "node node_modules/.bin/vite"},
					{Key: "User", Value: "dev"},
					{Key: "Cwd", Value: "/srv/shop"},
					{Key: "Framework", Value: "Vite"},
					{Key: "Project", Value: "/srv/shop"},
					{Key: "Branch", Value: "feat/cart"},
				},
				Terminator: fakeTerminator("kill 4711"),
			},
		}},
	}
}

func TestText_DevServerDetail(t *testing.T) {
	golden(t, "text_detail_dev_server.golden", renderText(t, Colors{}, devServerReport()))
}

func TestText_DevServerOverview(t *testing.T) {
	golden(t, "text_overview_dev_server.golden", renderOverview(t, Options{Width: 100}, []report.PortReport{devServerReport()}))
}

func TestJSON_DevServer(t *testing.T) {
	golden(t, "json_dev_server.golden", renderJSON(t, devServerReport()))
}
