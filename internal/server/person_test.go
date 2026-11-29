package server

import (
	"testing"

	"github.com/abjelosevic88/pocket-homelab-analytics/internal/config"
)

// 0.10.0: a visit with one page, no time on it, no scrolling and nothing
// done is a "Likely robot" once it is over (30 minutes) — the time a page
// was looked at only arrives when it is left. The list says how many, each
// visit says so, and "person" is a dimension like any other (filter, top list).
func TestLikelyRobots(t *testing.T) {
	a := newApp(t, func(c *config.Config) { c.TrustProxy = true }) // the test's X-Forwarded-For is the visitor
	a.s.cfg.DemoData = true
	site := a.ok(a.alice, "POST", "/api/v1/sites", map[string]any{"domain": "shop.test"})
	sid := id(site)
	base := "/api/v1/sites/" + sid
	hit := func(ip string, body map[string]any) {
		t.Helper()
		body["d"] = "shop.test"
		a.hit(body, ip, chromeUA, nil)
		a.s.waitFlushed()
	}
	// a robot: one page, nothing else
	hit("2.2.2.1", map[string]any{"n": "pageview", "u": "https://shop.test/apps/one"})
	// a reader: one page, read it for 8 s
	hit("2.2.2.2", map[string]any{"n": "pageview", "u": "https://shop.test/"})
	hit("2.2.2.2", map[string]any{"n": "engagement", "u": "https://shop.test/", "e": 8000, "sd": 40})
	// a quick look that scrolled: a person
	hit("2.2.2.3", map[string]any{"n": "pageview", "u": "https://shop.test/"})
	hit("2.2.2.3", map[string]any{"n": "engagement", "u": "https://shop.test/", "e": 400, "sd": 60})
	// two pages, no time reported: a person clicking through
	hit("2.2.2.4", map[string]any{"n": "pageview", "u": "https://shop.test/"})
	hit("2.2.2.4", map[string]any{"n": "pageview", "u": "https://shop.test/pricing"})

	// still going on: not judged yet
	v := a.ok(a.alice, "GET", base+"/visits?range=7d", nil)
	if num(v, "total") != 4 || num(v, "no_sign") != 0 {
		t.Fatalf("fresh visits: total %v no_sign %v", v["total"], v["no_sign"])
	}
	// an hour later they are all over
	if _, err := a.st.DB.Exec(`UPDATE visits SET started = started - 3600, last = last - 3600`); err != nil {
		t.Fatal(err)
	}
	v = a.ok(a.alice, "GET", base+"/visits?range=7d", nil)
	if num(v, "total") != 4 || num(v, "no_sign") != 1 {
		t.Fatalf("visits: total %v no_sign %v", v["total"], v["no_sign"])
	}
	robots := 0
	for _, x := range v["visits"].([]any) {
		m := x.(map[string]any)
		if m["no_sign"] == true {
			robots++
			if str(m, "entry") != "/apps/one" {
				t.Fatalf("wrong visit marked: %v", m)
			}
		}
	}
	if robots != 1 {
		t.Fatalf("marked visits: %d", robots)
	}
	// hide them: the filter the Visits page and the site page use
	hid := a.ok(a.alice, "GET", base+"/visits?range=7d&f=!person:Likely+robot", nil)
	if num(hid, "total") != 3 || num(hid, "no_sign") != 0 {
		t.Fatalf("hidden: total %v no_sign %v", hid["total"], hid["no_sign"])
	}
	st := a.ok(a.alice, "GET", base+"/stats?range=7d&f=!person:Likely+robot", nil)["totals"].(map[string]any)
	if num(st, "visits") != 3 {
		t.Fatalf("stats without robots: %v", st)
	}
	rows := a.ok(a.alice, "GET", base+"/breakdown?range=7d&dim=person", nil)["rows"].([]any)
	got := map[string]float64{}
	for _, r := range rows {
		m := r.(map[string]any)
		got[str(m, "value")] = num(m, "visits")
	}
	if got["Person"] != 3 || got["Likely robot"] != 1 || len(got) != 2 {
		t.Fatalf("breakdown: %v", rows)
	}
}
