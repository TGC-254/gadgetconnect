package web

import (
	"html/template"
	"time"

	"gadgetconnect/internal/state"
)

// funcMap provides helpers for the dashboard template.
// customerStatusBar is a pre-computed bar for the customer breakdown chart.
type customerStatusBar struct {
	Status  string
	Count   int
	Percent int
	Color   string
	BgColor string
}

func buildStatusBars(counts map[string]int, total int) []customerStatusBar {
	statuses := []struct {
		Name    string
		Color   string
		BgColor string
	}{
		{"Active", "#17663a", "#e8f4ec"},
		{"Warm", "#8a5a00", "#fff3cd"},
		{"At Risk", "#b44d12", "#ffecd2"},
		{"Lapsed", "#b91c1c", "#fee2e2"},
	}
	var bars []customerStatusBar
	for _, s := range statuses {
		c := counts[s.Name]
		if c == 0 {
			continue
		}
		pct := 0
		if total > 0 {
			pct = c * 100 / total
			if pct == 0 && c > 0 {
				pct = 1
			}
		}
		bars = append(bars, customerStatusBar{
			Status: s.Name, Count: c, Percent: pct,
			Color: s.Color, BgColor: s.BgColor,
		})
	}
	return bars
}

var funcMap = template.FuncMap{
	"runStatusBg": func(s string) string {
		switch s {
		case "succeeded", "sent":
			return "#e8f4ec"
		case "failed":
			return "#fee2e2"
		case "running":
			return "#fff3cd"
		case "skipped":
			return "#eef1f5"
		default:
			return "#eef1f5"
		}
	},
	"runStatusColor": func(s string) string {
		switch s {
		case "succeeded", "sent":
			return "#17663a"
		case "failed":
			return "#b91c1c"
		case "running":
			return "#8a5a00"
		case "skipped":
			return "#5d6675"
		default:
			return "#5d6675"
		}
	},
	"fmtTime": func(t time.Time) string {
		if t.IsZero() {
			return "-"
		}
		return t.Format("02 Jan 2006 15:04")
	},
	"fmtDuration": func(start, end time.Time) string {
		if start.IsZero() || end.IsZero() {
			return "-"
		}
		d := end.Sub(start)
		return d.Round(time.Second).String()
	},
	"maskPhone": func(phone string) string {
		if len(phone) <= 6 {
			return phone
		}
		return phone[:3] + "***" + phone[len(phone)-3:]
	},
	"hasSummary": func(s interface{}) bool {
		if s == nil {
			return false
		}
		if sp, ok := s.(*state.SyncSummaryData); ok {
			return sp != nil
		}
		return false
	},
}

var clientDashboardTemplate = template.Must(template.New("client-dashboard").Funcs(funcMap).Parse(`<!doctype html>
<html lang="en">
<head>
	<meta charset="utf-8">
	<meta name="viewport" content="width=device-width, initial-scale=1">
	<title>GadgetConnect Dashboard</title>
	<style>
		:root { color-scheme: light; font-family: Inter, ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; }
		* { box-sizing: border-box; }
		body { margin: 0; background: #f6f7f9; color: #171a1f; }
		header { background: #ffffff; border-bottom: 1px solid #d8dde6; padding: 18px 24px; display: flex; align-items: center; justify-content: space-between; }
		header h1 { font-size: 22px; margin: 0; }
		header .subtitle { color: #5d6675; font-size: 14px; }
		main { max-width: 1120px; margin: 0 auto; padding: 24px; }
		.grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(260px, 1fr)); gap: 16px; }
		.grid-2 { display: grid; grid-template-columns: repeat(auto-fit, minmax(340px, 1fr)); gap: 16px; }
		.card { background: #ffffff; border: 1px solid #d8dde6; border-radius: 10px; padding: 20px; }
		.card h2 { font-size: 15px; color: #5d6675; text-transform: uppercase; letter-spacing: 0.5px; margin: 0 0 14px; font-weight: 600; }
		.metric { font-size: 32px; font-weight: 700; margin: 4px 0; line-height: 1.1; }
		.metric-sm { font-size: 22px; font-weight: 700; }
		.metric-label { color: #5d6675; font-size: 13px; margin-top: 2px; }
		.muted { color: #5d6675; font-size: 13px; }
		.metric-row { display: flex; gap: 24px; flex-wrap: wrap; margin-top: 12px; }
		.metric-item { text-align: center; min-width: 70px; }
		.pill { display: inline-flex; align-items: center; padding: 3px 10px; border-radius: 999px; font-weight: 600; font-size: 12px; }
		.status-running { background: #fff3cd; color: #8a5a00; }
		.status-idle { background: #e8f4ec; color: #17663a; }

		.bar-chart { display: flex; gap: 6px; align-items: flex-end; height: 48px; margin: 12px 0 4px; }
		.bar { border-radius: 4px 4px 0 0; min-width: 28px; flex: 1; position: relative; display: flex; align-items: flex-end; justify-content: center; }
		.bar span { font-size: 11px; font-weight: 600; padding-bottom: 4px; }
		.bar-label { text-align: center; font-size: 11px; color: #5d6675; margin-top: 2px; }
		.bar-labels { display: flex; gap: 6px; }
		.bar-labels div { flex: 1; min-width: 28px; }

		table { width: 100%; border-collapse: collapse; font-size: 13px; }
		th { text-align: left; padding: 8px 10px; color: #5d6675; font-weight: 600; border-bottom: 2px solid #d8dde6; font-size: 12px; text-transform: uppercase; letter-spacing: 0.3px; }
		td { padding: 8px 10px; border-bottom: 1px solid #eef1f5; }
		tr:last-child td { border-bottom: 0; }
		.table-scroll { overflow-x: auto; }

		.change-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 10px; }
		.change-item { background: #f6f7f9; border-radius: 8px; padding: 12px; text-align: center; }
		.change-item .val { font-size: 24px; font-weight: 700; }
		.change-item .lbl { font-size: 12px; color: #5d6675; margin-top: 2px; }

		.refresh-btn { padding: 8px 14px; border: 1px solid #d8dde6; border-radius: 6px; background: white; font-size: 13px; font-weight: 600; cursor: pointer; color: #171a1f; }
		.refresh-btn:hover { background: #f6f7f9; }

		.empty-state { text-align: center; padding: 32px 16px; color: #5d6675; }
		.section { margin-top: 20px; }
		@media (max-width: 640px) {
			main { padding: 12px; }
			.grid { grid-template-columns: 1fr; }
			.grid-2 { grid-template-columns: 1fr; }
			.change-grid { grid-template-columns: 1fr 1fr; }
		}
	</style>
</head>
<body>
	<header>
		<div>
			<h1>GadgetConnect</h1>
			<div class="subtitle">Client Dashboard</div>
		</div>
		<div style="display:flex;gap:10px;align-items:center">
			<span class="pill {{if .Status.Running}}status-running{{else}}status-idle{{end}}">
				{{if .Status.Running}}Syncing...{{else}}Idle{{end}}
			</span>
			<button class="refresh-btn" onclick="location.reload()">Refresh</button>
		</div>
	</header>

	<main>
		<!-- Top metrics row -->
		<div class="grid" style="margin-bottom:16px">
			<div class="card">
				<h2>Last Sync</h2>
				{{if .Status.LastStartedAt.IsZero}}
					<div class="empty-state">No sync runs yet</div>
				{{else}}
					<div class="metric-sm">{{fmtTime .Status.LastStartedAt}}</div>
					<div class="muted">
						{{if .Status.LastDuration}}Duration: {{.Status.LastDuration}}{{end}}
						{{if .Status.LastTriggeredBy}} &middot; Triggered by: {{.Status.LastTriggeredBy}}{{end}}
					</div>
					{{if .Status.LastError}}<div style="color:#b91c1c;font-size:13px;margin-top:6px">Error: {{.Status.LastError}}</div>{{end}}
				{{end}}
			</div>

			<div class="card">
				<h2>People Reached</h2>
				<div class="metric" style="color:#1264a3">{{.WAStats.UniquePhones}}</div>
				<div class="metric-label">unique contacts messaged</div>
				<div class="metric-row">
					<div class="metric-item">
						<div class="metric-sm" style="color:#17663a">{{.WAStats.TotalSent}}</div>
						<div class="metric-label">sent</div>
					</div>
					<div class="metric-item">
						<div class="metric-sm" style="color:#8a5a00">{{.WAStats.TotalSkipped}}</div>
						<div class="metric-label">skipped</div>
					</div>
					<div class="metric-item">
						<div class="metric-sm" style="color:#b91c1c">{{.WAStats.TotalFailed}}</div>
						<div class="metric-label">failed</div>
					</div>
				</div>
			</div>

			<div class="card">
				<h2>Sync Runs</h2>
				<div class="metric">{{.Status.RunsStarted}}</div>
				<div class="metric-label">total runs</div>
				<div class="metric-row">
					<div class="metric-item">
						<div class="metric-sm" style="color:#17663a">{{.Status.RunsSucceeded}}</div>
						<div class="metric-label">succeeded</div>
					</div>
					<div class="metric-item">
						<div class="metric-sm" style="color:#b91c1c">{{.Status.RunsFailed}}</div>
						<div class="metric-label">failed</div>
					</div>
				</div>
			</div>
		</div>

		<!-- What changed + Customer breakdown -->
		<div class="grid-2 section">
			<div class="card">
				<h2>What Changed (Last Sync)</h2>
				{{if hasSummary .Summary}}
				<div class="change-grid">
					<div class="change-item">
						<div class="val" style="color:#1264a3">{{.Summary.CustomersUpserted}}</div>
						<div class="lbl">Customers Updated</div>
					</div>
					<div class="change-item">
						<div class="val" style="color:#5d6675">{{.Summary.CustomersUnchanged}}</div>
						<div class="lbl">Customers Unchanged</div>
					</div>
					<div class="change-item">
						<div class="val" style="color:#1264a3">{{.Summary.ProductsUpserted}}</div>
						<div class="lbl">Products Updated</div>
					</div>
					<div class="change-item">
						<div class="val" style="color:#5d6675">{{.Summary.ProductsUnchanged}}</div>
						<div class="lbl">Products Unchanged</div>
					</div>
					<div class="change-item">
						<div class="val" style="color:#8a5a00">{{.Summary.StockEvents}}</div>
						<div class="lbl">Stock Events</div>
					</div>
					<div class="change-item">
						<div class="val" style="color:#b91c1c">{{.Summary.CustomerErrors}}</div>
						<div class="lbl">Errors</div>
					</div>
				</div>
				<div class="muted" style="margin-top:12px">
					{{.Summary.OrdersFetched}} orders &middot; {{.Summary.ContactsFetched}} contacts &middot; {{.Summary.ProductsTotal}} products fetched from Zoho
				</div>
				{{else}}
				<div class="empty-state">No sync data available yet</div>
				{{end}}
			</div>

			<div class="card">
				<h2>Customer Breakdown</h2>
				{{if gt .TotalCustomers 0}}
				<div class="metric" style="margin-bottom:8px">{{.TotalCustomers}} <span style="font-size:14px;font-weight:400;color:#5d6675">total customers</span></div>
				{{range .StatusBars}}
				<div style="display:flex;align-items:center;gap:10px;margin:6px 0">
					<div style="width:80px;font-size:13px;font-weight:600;color:{{.Color}}">{{.Status}}</div>
					<div style="flex:1;background:#eef1f5;border-radius:4px;height:22px;overflow:hidden">
						<div style="width:{{.Percent}}%;background:{{.BgColor}};height:100%;border-radius:4px;min-width:24px;display:flex;align-items:center;justify-content:flex-end;padding-right:6px">
							<span style="font-size:11px;font-weight:600;color:{{.Color}}">{{.Count}}</span>
						</div>
					</div>
				</div>
				{{end}}
				{{else}}
				<div class="empty-state">No customer data yet. Run a sync to populate.</div>
				{{end}}
			</div>
		</div>

		<!-- Sync History -->
		<div class="card section">
			<h2>Recent Sync Runs</h2>
			{{if .Runs}}
			<div class="table-scroll">
			<table>
				<thead>
					<tr><th>#</th><th>Started</th><th>Duration</th><th>Triggered By</th><th>Status</th><th>Error</th></tr>
				</thead>
				<tbody>
				{{range .Runs}}
					<tr>
						<td>{{.ID}}</td>
						<td>{{fmtTime .StartedAt}}</td>
						<td>{{fmtDuration .StartedAt .FinishedAt}}</td>
						<td>{{.TriggeredBy}}</td>
						<td><span class="pill" style="background:{{runStatusBg .Status}};color:{{runStatusColor .Status}}">{{.Status}}</span></td>
						<td style="max-width:240px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">{{if .Error}}{{.Error}}{{else}}-{{end}}</td>
					</tr>
				{{end}}
				</tbody>
			</table>
			</div>
			{{else}}
			<div class="empty-state">No sync runs recorded yet</div>
			{{end}}
		</div>

		<!-- Recent Messages -->
		<div class="card section">
			<h2>Recent WhatsApp Messages</h2>
			{{if .RecentMessages}}
			<div class="table-scroll">
			<table>
				<thead>
					<tr><th>Phone</th><th>Template</th><th>Status</th><th>Sent At</th></tr>
				</thead>
				<tbody>
				{{range .RecentMessages}}
					<tr>
						<td>{{maskPhone .Phone}}</td>
						<td><code style="background:#eef1f5;padding:2px 6px;border-radius:4px;font-size:12px">{{.TemplateName}}</code></td>
						<td><span class="pill" style="background:{{runStatusBg .Status}};color:{{runStatusColor .Status}}">{{.Status}}</span></td>
						<td>{{fmtTime .SentAt}}</td>
					</tr>
				{{end}}
				</tbody>
			</table>
			</div>
			{{else}}
			<div class="empty-state">No messages sent yet</div>
			{{end}}
		</div>
	</main>
</body>
</html>`))
