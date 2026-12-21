package server

import (
	"math"
	"time"

	"github.com/abjelosevic88/pocket-homelab-analytics/internal/gsc"
	"github.com/abjelosevic88/pocket-homelab-analytics/internal/store"
)

// Made-up Google numbers for the demo sites, so the Google Search panel
// has something to show without a key.

var demoGoogleBase = map[string]float64{"maplebakery.example": 46, "fieldnotes.example": 15}

// demoDay is a made-up day: busier at weekends for the bakery, slowly growing.
func demoDay(domain string, day time.Time) store.GDay {
	base := demoGoogleBase[domain]
	n := float64(day.Unix() / 86400)
	wave := 1 + 0.22*math.Sin(n/5.3) + 0.12*math.Sin(n/1.7)
	if wd := day.Weekday(); wd == time.Saturday || wd == time.Sunday {
		wave *= 1.25
	}
	grow := 1 - math.Min(0.5, time.Since(day).Hours()/24/700)
	clicks := math.Round(base * wave * grow)
	shown := math.Round(clicks * (13 + 3*math.Sin(n/9)))
	return store.GDay{Day: day.Format("2006-01-02"), Clicks: int64(clicks), Impressions: int64(shown), Position: 6.4 + 1.1*math.Sin(n/11)}
}

func (s *Server) demoGoogle(site *store.Site, sp span) googleOut {
	out := googleOut{State: "off", Series: []gPoint{}, PreviousSeries: []gPoint{}, Countries: []gRow{}, Devices: []gRow{}, Types: []gRow{}}
	if demoGoogleBase[site.Domain] == 0 {
		return out
	}
	loc := sp.From.Location()
	last := dayStart(time.Now().In(loc)).AddDate(0, 0, -2) // Google is two days behind
	first := last.AddDate(0, -16, 0)
	days := func(from, to time.Time) []store.GDay {
		var list []store.GDay
		for d := from; d.Before(to); d = d.AddDate(0, 0, 1) {
			if !d.Before(first) && !d.After(last) {
				list = append(list, demoDay(site.Domain, d))
			}
		}
		return list
	}
	out.State, out.Demo, out.Property = "ok", true, "sc-domain:"+site.Domain
	out.From, out.To, out.Interval = sp.FromDay, sp.ToDay, sp.Interval
	if out.Interval == "hour" {
		out.Interval = "day"
	}
	out.FirstDay, out.LastDay, out.Synced = first.Format("2006-01-02"), last.Format("2006-01-02"), time.Now().Add(-40*time.Minute).Unix()
	out.LastStart = last.Unix()
	out.Series, out.Totals = gBuckets(days(sp.From, sp.To), sp.From, sp.To, out.Interval, 1)
	out.PreviousSeries, out.Previous = gBuckets(days(sp.PFrom, sp.PTo), sp.PFrom, sp.PTo, out.Interval, 1)
	out.HasPrevious = true
	share := func(parts []struct {
		name string
		part float64
		pos  float64
	}) []gRow {
		rows := []gRow{}
		for _, p := range parts {
			r := gRow{Name: p.name}
			r.add(store.GDay{Clicks: int64(float64(out.Totals.Clicks)*p.part + 0.5), Impressions: int64(float64(out.Totals.Impressions)*p.part*(0.8+p.pos/12) + 0.5), Position: p.pos})
			r.done()
			if r.Impressions > 0 {
				rows = append(rows, r)
			}
		}
		return rows
	}
	type part = struct {
		name string
		part float64
		pos  float64
	}
	if site.Domain == "maplebakery.example" {
		out.Countries = share([]part{{"BA", 0.62, 3.1}, {"HR", 0.11, 6.8}, {"RS", 0.09, 7.4}, {"DE", 0.07, 9.2}, {"AT", 0.05, 8.8}, {"US", 0.03, 14.6}, {"GB", 0.02, 12.1}, {"SI", 0.01, 9.9}})
	} else {
		out.Countries = share([]part{{"US", 0.38, 5.9}, {"DE", 0.14, 4.8}, {"GB", 0.11, 5.2}, {"IN", 0.09, 8.7}, {"FR", 0.07, 6.1}, {"NL", 0.06, 4.4}, {"CA", 0.05, 6.3}, {"BA", 0.03, 2.2}, {"PL", 0.03, 7.0}})
	}
	out.Devices = share([]part{{"Phone", 0.58, 6.9}, {"Desktop", 0.38, 5.6}, {"Tablet", 0.04, 7.3}})
	out.Types = share([]part{{"web", 1, out.Totals.Position}, {"image", 0.07, 11.3}, {"video", 0.004, 4.0}})
	return out
}

func demoSitemaps(site *store.Site) sitemapsOut {
	out := sitemapsOut{State: "off", Sitemaps: []gsc.Sitemap{}}
	if demoGoogleBase[site.Domain] == 0 {
		return out
	}
	now := time.Now()
	out.State, out.Demo, out.Property = "ok", true, "sc-domain:"+site.Domain
	out.Sitemaps = []gsc.Sitemap{
		{Path: "https://" + site.Domain + "/sitemap-index.xml", Index: true, Submitted: now.AddDate(0, -5, 0).Unix(), Downloaded: now.Add(-26 * time.Hour).Unix(), Pages: 41, Images: 18},
		{Path: "https://" + site.Domain + "/blog/sitemap.xml", Submitted: now.AddDate(0, -2, 0).Unix(), Downloaded: now.Add(-70 * time.Hour).Unix(), Pages: 17, Warnings: 1},
	}
	out.NotGiven = []string{"https://" + site.Domain + "/news-sitemap.xml"}
	return out
}

func demoPages(site *store.Site) gpagesOut {
	out := gpagesOut{State: "off", Pages: []store.GPage{}, Reasons: []gReason{}, Rich: []gRichSum{}}
	if demoGoogleBase[site.Domain] == 0 {
		return out
	}
	now := time.Now()
	base := "https://" + site.Domain
	add := func(path, verdict, coverage string, crawledDaysAgo int, rich ...store.GRich) {
		p := store.GPage{URL: base + path, Source: "sitemap", Checked: now.Add(-time.Duration(len(out.Pages)+2) * 3 * time.Hour).Unix(), Verdict: verdict, Indexed: verdict == "PASS", Coverage: coverage,
			Robots: "ALLOWED", Indexing: "INDEXING_ALLOWED", Fetch: "SUCCESSFUL", CrawledAs: "MOBILE", GoogleCanonical: base + path, UserCanonical: base + path, Rich: rich}
		if crawledDaysAgo > 0 {
			p.Crawled = now.AddDate(0, 0, -crawledDaysAgo).Unix()
		}
		out.Pages = append(out.Pages, p)
	}
	crumbs := store.GRich{Type: "Breadcrumbs", Items: 1}
	ok := "Submitted and indexed"
	var paths []string
	if site.Domain == "maplebakery.example" {
		paths = []string{"/", "/menu", "/cakes/birthday", "/cakes/wedding", "/catering", "/visit-us", "/blog/best-burek-in-town", "/blog/sourdough-at-home", "/about", "/order"}
	} else {
		paths = []string{"/", "/posts/sqlite-is-enough", "/posts/self-hosting-on-a-raspberry-pi", "/posts/one-binary-apps", "/posts/backups-that-work", "/about", "/posts/tailscale-at-home", "/now"}
	}
	for i, p := range paths {
		switch {
		case i == len(paths)-1:
			add(p, "NEUTRAL", "Discovered - currently not indexed", 0)
		case i == len(paths)-2:
			add(p, "NEUTRAL", "Crawled - currently not indexed", 19)
		case i == 4:
			add(p, "PASS", ok, 6, store.GRich{Type: "Breadcrumbs", Items: 1, Warnings: 1})
		case i == 0:
			add(p, "PASS", ok, 1)
		default:
			add(p, "PASS", ok, 2+i*2, crumbs)
		}
	}
	out.Pages = append(out.Pages, store.GPage{URL: base + "/new-this-week", Source: "sitemap"})
	out.State, out.Demo, out.Property, out.Listed = "ok", true, "sc-domain:"+site.Domain, now.Add(-5*time.Hour).Unix()
	summarisePages(&out)
	return out
}
