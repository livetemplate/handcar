//go:build browser

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// diagramKinds is one document per kind of diagram, with what a tap on each part
// must say: the part's name, and the line that draws it.
var diagramKinds = []struct {
	name, text string
	want       []string
}{
	{"flowchart", "# F\n\n```mermaid\ngraph TD\n  %% Web is not drawn here\n  Web[Web server] -->|reads| DB[(Main database)]\n  Web --> my_q{{Queue for DB}}\n  my_q --> api-gw --> DB\n  subgraph Back[Back end]\n    DB\n    api\n  end\n  api --> DB\n  Web --> DB\n```\n", []string{
		"Web server L6", "Main database L6", "Queue for DB L7", "api-gw L8", "api L11", "Back end L9",
		"Web server → Main database: reads L6", "Web server → Queue for DB L7", "Queue for DB → api-gw L8",
		"api-gw → Main database L8", "api → Main database L13", "Web server → Main database L14",
	}},
	{"sequence", "# S\n\n```mermaid\nsequenceDiagram\n  participant A as Alice\n  actor Bob\n  A->>+Bob: Hello\n  Note over A,Bob: about A->>Bob\n  Bob-->>-A: Hi\n  A->>A: think\n  A->>Bob: Bye\n```\n", []string{"Alice L5", "Bob L6", "Alice → Bob: Hello L7", "Bob → Alice: Hi L9", "Alice → Alice: think L10", "Alice → Bob: Bye L11"}},
	{"state", "# T\n\n```mermaid\nstateDiagram-v2\n  [*] --> Idle\n  Idle --> Running : start\n  Running --> Idle : stop\n  Running --> [*]\n```\n", []string{"Idle L5", "Running L6", "[*] → Idle L5", "Idle → Running: start L6", "Running → Idle: stop L7", "Running → [*] L8"}},
	{"composite state", "# U\n\n```mermaid\nstateDiagram-v2\n  [*] --> Active\n  state Active {\n    [*] --> Open\n    Open --> Closed : close\n  }\n  Active --> Failed : error\n  Failed --> Active : retry\n  state \"On hold\" as Hold {\n    Wait --> Ask\n  }\n  Active --> Hold\n```\n", []string{
		"Active L6", "Open L7", "Closed L8", "Failed L10", "[*] → Active L5", "[*] → Open L7", "Open → Closed: close L8", "Active → Failed: error L10", "Failed → Active: retry L11",
		"On hold L12", "Wait L13", "Ask L13", "Wait → Ask L13", "Active → On hold L15",
	}},
	{"hard names", "# H\n\n```mermaid\n---\ntitle: Names\n---\ngraph LR\n  客户管理 --> 订单\n  客户 -- calls 订单 (v1) --> 订单\n  A--xC\n  A-->C\n  A--oC\n  subgraph Web tier\n    Web --> API & DB\n  end\n  API <-->|\"sync, both\"| DB\n  API ==> C; DB -.-> C\n  classDef hot fill:#f96\n  class API,DB hot\n```\n", []string{
		"客户管理 L8", "订单 L8", "客户 L9", "A L10", "C L10", "Web L14", "API L14", "DB L14", "Web tier L13",
		"客户管理 → 订单 L8", "客户 → 订单: calls 订单 (v1) L9", "A → C L10", "A → C L11", "A → C L12",
		"Web → API L14", "Web → DB L14", "API → DB: sync, both L16", "API → C L17", "DB → C L17",
	}},
	{"busy sequence", "# B\n\n```mermaid\nsequenceDiagram\n  autonumber\n  box Front\n  participant W as Web to API\n  end\n  participant API as Gateway\n  W->>API: ask DB (main)\n  API->>DB: read\n  alt found\n    DB-->>API: row\n  else missing\n    DB-xAPI: none\n  end\n  loop each minute\n    W-)API: ping\n  end\n```\n", []string{
		"Web to API L7", "Gateway L9", "DB L11", "Web to API → Gateway: ask DB (main) L10", "Gateway → DB: read L11",
		"DB → Gateway: row L13", "DB → Gateway: none L15", "Web to API → Gateway: ping L18",
	}},
	{"class members", "# M\n\n```mermaid\nclassDiagram\n  class Order {\n    +Item[] items\n  }\n  class Item {\n    +int id\n  }\n  Order \"1\" *-- \"many\" Item : holds\n```\n", []string{"Order L5", "Item L8", "Order → Item: holds L11"}},
	{"entity bars", "# R\n\n```mermaid\nerDiagram\n  CUSTOMER }|..|{ ADDRESS : uses\n  CUSTOMER ||--o{ ADDRESS : owns\n```\n", []string{"CUSTOMER L5", "ADDRESS L5", "CUSTOMER → ADDRESS: uses L5", "CUSTOMER → ADDRESS: owns L6"}},
	{"class", "# C\n\n```mermaid\nclassDiagram\n  Animal <|-- Duck\n  Animal : +int age\n  class Duck{\n    +swim()\n  }\n```\n", []string{"Animal L5", "Duck L7", "Animal → Duck L5"}},
	{"entities", "# E\n\n```mermaid\nerDiagram\n  CUSTOMER ||--o{ ORDER : places\n  ORDER {\n    int id\n  }\n```\n", []string{"CUSTOMER L5", "ORDER L6", "CUSTOMER → ORDER: places L5"}},
}

// Every part of a diagram says its name and its line. The names come from ids
// inside mermaid's drawing, so this is also what a new mermaid must pass.
func TestE2E_DiagramParts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "docs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i, k := range diagramKinds {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("d%d.md", i)), []byte(k.text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p := bootChromeAgainstRepo(t, dir, 1200, 900, "--agent", "--no-update")
	diag := captureDiag(t, p)
	p.waitReady()
	var mu sync.Mutex
	var sent []string
	chromedp.ListenTarget(p.ctx, func(ev any) {
		if f, ok := ev.(*network.EventWebSocketFrameSent); ok {
			var m struct {
				Action string
				Data   struct {
					From, To int
					Text     string
				}
			}
			if json.Unmarshal([]byte(f.Response.PayloadData), &m) == nil && m.Action == "selectDiagramPart" {
				at := fmt.Sprintf("L%d", m.Data.From)
				if m.Data.From != m.Data.To {
					at += fmt.Sprintf("-L%d", m.Data.To) // not sure of the line
				}
				mu.Lock()
				sent = append(sent, m.Data.Text+" "+at)
				mu.Unlock()
			}
		}
	})
	if err := chromedp.Run(p.ctx, chromedp.Evaluate("window.__errs = []; { const e = console.error; console.error = (...a) => { __errs.push(a.map(x => x && x.stack || String(x)).join(' ')); e(...a); } }", nil)); err != nil {
		t.Fatal(err)
	}
	for i, k := range diagramKinds {
		t.Run(k.name, func(t *testing.T) {
			p.clickFile(fmt.Sprintf("d%d.md", i))
			waitJSDiag(t, p, "document.querySelectorAll('.md-mermaid svg .dg-part').length > 0 && document.querySelector('.md-view').dataset.key === 'md-d"+fmt.Sprint(i)+".md'", "the diagram", diag)
			mu.Lock()
			sent = nil
			mu.Unlock()
			// One after the other: livetemplate drops what comes faster than about ten
			// a second.
			n := evalInt(t, p, "(() => { const e = [...document.querySelectorAll('.md-mermaid svg .dg-part')]; e.forEach((x, i) => setTimeout(() => x.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true })), i * 120)); return e.length })()")
			for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
				mu.Lock()
				done := len(sent) >= n
				mu.Unlock()
				if done {
					break
				}
			}
			mu.Lock()
			got := slices.Clone(sent)
			mu.Unlock()
			slices.Sort(got)
			got = slices.Compact(got)
			want := slices.Clone(k.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("%d elements say\n  %s\nwant\n  %s%s", n, strings.Join(got, "\n  "), strings.Join(want, "\n  "), diag())
			}
			if errs := evalStr(t, p, "__errs.join('\\n')"); errs != "" {
				t.Errorf("console errors:\n%s", errs)
			}
			// Every part can show that it is picked: a shape of it takes the accent.
			plain := evalStr(t, p, `(() => {
				const probe = document.querySelector('.md-view').appendChild(document.createElement('i'));
				probe.style.color = 'var(--accent)';
				const accent = getComputedStyle(probe).color;
				probe.remove();
				return [...document.querySelectorAll('.dg-part:not(g.label, text)')].filter(e => {
					const had = e.classList.contains('dg-picked');
					e.classList.add('dg-picked');
					const shows = [e, ...e.querySelectorAll('*')].some(x => x.matches('rect, polygon, circle, ellipse, path, line') && getComputedStyle(x).stroke === accent);
					e.classList.toggle('dg-picked', had);
					return !shows;
				}).map(e => e.outerHTML.slice(0, 160)).join('\n');
			})()`)
			if plain != "" {
				t.Errorf("parts that look the same when picked:\n%s", plain)
			}
			captureShot(t, p.ctx, "diagram-"+strings.ReplaceAll(k.name, " ", "-"))
		})
	}
}

// With a mouse and with a finger: a tap on a box, and on a thin arrow, opens
// the box for a comment that quotes it. The part stays marked while its
// comment is open, and a second tap opens the thread.
func TestE2E_DiagramComment(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h int64
	}{{"desktop", 1200, 900}, {"phone", 390, 844}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "docs")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			doc := filepath.Join(dir, "system.md")
			if err := os.WriteFile(doc, []byte(diagramKinds[0].text), 0o644); err != nil {
				t.Fatal(err)
			}
			p := bootChromeAgainstRepo(t, doc, int(tc.w), int(tc.h), "--agent", "--as-is", "--no-update")
			diag := captureDiag(t, p)
			phone := tc.name == "phone"
			if err := chromedp.Run(p.ctx, chromedp.EmulateViewport(tc.w, tc.h)); err != nil {
				t.Fatal(err)
			}
			if phone {
				if err := chromedp.Run(p.ctx, emulation.SetTouchEmulationEnabled(true), emulation.SetEmitTouchEventsForMouse(true)); err != nil {
					t.Fatal(err)
				}
			}
			if err := chromedp.Run(p.ctx, chromedp.Navigate(p.url)); err != nil {
				t.Fatal(err)
			}
			waitLive(t, p, "the document", diag)
			waitJSDiag(t, p, "document.querySelectorAll('.dg-part').length > 0", "the diagram", diag)
			// tap touches the page at the middle of what js names.
			tap := func(js string) {
				t.Helper()
				var at [2]float64
				if err := chromedp.Run(p.ctx,
					chromedp.Evaluate("("+js+").scrollIntoView({ block: 'center' })", nil), chromedp.Sleep(200*time.Millisecond),
					chromedp.Evaluate("(e => { if (e.getPointAtLength) { const q = e.getPointAtLength(e.getTotalLength() / 2).matrixTransform(e.getScreenCTM()); return [q.x, q.y + 4]; } const r = e.getBoundingClientRect(); return [r.x + r.width / 2, r.y + r.height / 2]; })("+js+")", &at)); err != nil {
					t.Fatalf("%s: %v%s", js, err, diag())
				}
				act := chromedp.MouseClickXY(at[0], at[1])
				if phone {
					act = chromedp.ActionFunc(func(ctx context.Context) error {
						if err := input.DispatchTouchEvent(input.TouchStart, []*input.TouchPoint{{X: at[0], Y: at[1]}}).Do(ctx); err != nil {
							return err
						}
						return input.DispatchTouchEvent(input.TouchEnd, []*input.TouchPoint{}).Do(ctx)
					})
				}
				if err := chromedp.Run(p.ctx, act); err != nil {
					t.Fatalf("tap %s at %v: %v%s", js, at, err, diag())
				}
			}
			quoted := func(want string) {
				t.Helper()
				waitJSDiag(t, p, fmt.Sprintf("document.querySelector('.composer .selection-snippet')?.textContent === %q", want), "a box for a comment on "+want, diag)
			}
			store := func(body string) {
				t.Helper()
				if err := chromedp.Run(p.ctx, chromedp.SendKeys(".composer textarea", body, chromedp.ByQuery), chromedp.Click("button[name='addComment']", chromedp.ByQuery)); err != nil {
					t.Fatalf("%v%s", err, diag())
				}
				waitJSDiag(t, p, fmt.Sprintf("[...document.querySelectorAll('.inline-comment')].some(c => c.textContent.includes(%q))", body), "the comment", diag)
			}
			part := func(id string) string {
				return "document.querySelector('.md-mermaid g.node[id*=\"-flowchart-" + id + "-\"]')"
			}
			arrow := "document.querySelector('.md-mermaid path[data-id=\"L_Web_my_q_0\"]')"

			// A tap on a part closes an open menu, as a tap anywhere does.
			menu := "document.querySelector('header.bar .queue-trigger').closest('.tb-dropdown')"
			if err := chromedp.Run(p.ctx, chromedp.Evaluate(menu+".querySelector('.queue-trigger').click()", nil)); err != nil {
				t.Fatal(err)
			}
			waitJSDiag(t, p, menu+".classList.contains('open')", "the open menu", diag)
			if err := chromedp.Run(p.ctx, chromedp.Evaluate(part("DB")+".dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))", nil)); err != nil {
				t.Fatal(err)
			}
			waitJSDiag(t, p, "!"+menu+".classList.contains('open')", "the menu to close", diag)
			tap(part("DB"))
			quoted("Main database")
			waitJSDiag(t, p, part("DB")+".classList.contains('dg-picked')", "the picked part", diag)
			captureShot(t, p.ctx, "diagram-picked-"+tc.name)
			store("which one?")
			waitJSDiag(t, p, part("DB")+".classList.contains('dg-commented') && !"+part("DB")+".classList.contains('dg-picked')", "the mark", diag)
			tap(arrow)
			quoted("Web server → Queue for DB")
			store("can this fail?")
			waitJSDiag(t, p, arrow+".classList.contains('dg-commented')", "the arrow's mark", diag)
			captureShot(t, p.ctx, "diagram-marked-"+tc.name)

			// Again on the box: its thread, not a second comment.
			tap(part("DB"))
			waitJSDiag(t, p, "!!document.querySelector('.reply-composer textarea, .inline-comment textarea') && !document.querySelector('.composer .selection-snippet')", "the thread", diag)
			// Beside the parts: the whole diagram.
			if err := chromedp.Run(p.ctx, chromedp.Evaluate("document.querySelector('.md-mermaid-svg').click()", nil)); err != nil {
				t.Fatal(err)
			}
			waitJSDiag(t, p, "document.querySelector('.composer')?.textContent.includes('the whole diagram · L4-L14')", "a box for the whole diagram", diag)
			// Or from a part's box, which offers it and keeps what was typed.
			tap(part("Web"))
			quoted("Web server")
			captureShot(t, p.ctx, "diagram-offer-"+tc.name)
			if err := chromedp.Run(p.ctx, chromedp.SendKeys(".composer textarea", "too much in one", chromedp.ByQuery), chromedp.Sleep(400*time.Millisecond), chromedp.Click(".composer .whole-offer", chromedp.ByQuery)); err != nil {
				t.Fatalf("%v%s", err, diag())
			}
			waitJSDiag(t, p, "document.querySelector('.composer')?.textContent.includes('the whole diagram · L4-L14') && !document.querySelector('.composer .whole-offer') && !document.querySelector('.dg-picked') && document.querySelector('.composer textarea').value === 'too much in one'", "the offer to change the box", diag)
			captureShot(t, p.ctx, "diagram-whole-"+tc.name)

			out, _, code := runCLI(t, 10*time.Second, p.binary, "comments", "--out", p.store, "--json")
			var agent []struct {
				Text     string
				FromLine int `json:"from_line"`
				ToLine   int `json:"to_line"`
			}
			if err := json.Unmarshal([]byte(out), &agent); code != 0 || err != nil || len(agent) != 2 ||
				agent[0].Text != "Main database" || agent[0].FromLine != 6 || agent[1].Text != "Web server → Queue for DB" || agent[1].ToLine != 7 {
				t.Errorf("the agent reads (exit %d, %v):\n%s", code, err, out)
			}

			// A reload draws the diagram anew, with its marks.
			if err := chromedp.Run(p.ctx, chromedp.Reload()); err != nil {
				t.Fatal(err)
			}
			waitJSDiag(t, p, "document.querySelectorAll('.md-mermaid g.node.dg-commented').length === 1", "the mark after a reload", diag)
		})
	}
}
