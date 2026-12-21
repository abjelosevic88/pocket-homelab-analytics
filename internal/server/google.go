package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/abjelosevic88/pocket-homelab-analytics/internal/gsc"
	"github.com/abjelosevic88/pocket-homelab-analytics/internal/store"
)

// ---- a site in Google's results (Search Console) ----
//
// Beyond the search words (keywords.go) Google tells a site's owner how
// often the site was shown and clicked each day, from which countries and
// devices, which sitemaps it was given and whether each page is in its
// index. The daily numbers are copied here every few hours and kept:
// Google itself forgets them after 16 months. Pages are checked a few at a
// time, each about once a week (Google allows 2,000 checks a day).

const (
	googleStale    = 6 * time.Hour      // the daily numbers are read again after this
	googleFreshFor = 10                 // days read again each time: Google keeps correcting its newest days
	googlePageKeep = 7 * 24 * time.Hour // a page is checked again after this
	googlePageRun  = 50                 // pages checked in one round (a round each hour)
	googleMaxPages = 5000               // pages of a site that are followed
	sitemapMaxFile = 12 << 20
	sitemapMaxRead = 40 // sitemap files read for one site
	sitemapAgent   = "Mozilla/5.0 (compatible; PocketAnalytics/1.0; +sitemap)"
)

// sitemapHTTP reads a site's sitemaps: public addresses only (tests swap it).
var sitemapHTTP = iconHTTP

// googleAccess finds the key and the Search Console property of a site.
// state is "ok", "off" (no key), "no_property" or "error".
type googleAccess struct {
	State    string
	Error    string
	Email    string
	Property string
	Seen     []string
	key      *gsc.Key
}

func (s *Server) googleFor(ctx context.Context, site *store.Site) googleAccess {
	st, _ := s.store.GetSettings(ctx, site.UserID)
	if st.GoogleKey == "" {
		return googleAccess{State: "off"}
	}
	key, err := gsc.ParseKey(st.GoogleKey)
	if err != nil {
		return googleAccess{State: "error", Error: err.Error()}
	}
	a := googleAccess{Email: key.Email, key: key}
	props, err := s.properties(ctx, key)
	if err != nil {
		a.State, a.Error = "error", err.Error()
		return a
	}
	for _, d := range append([]string{site.Domain}, site.Also...) {
		if a.Property = gsc.PropertyFor(d, props); a.Property != "" {
			break
		}
	}
	if a.Property == "" {
		a.State, a.Seen = "no_property", props
		return a
	}
	a.State = "ok"
	return a
}

// ---- the numbers day by day ----

// gNum is how a site did in Google's results over some days.
type gNum struct {
	Clicks      int64   `json:"clicks"`
	Impressions int64   `json:"impressions"`
	CTR         float64 `json:"ctr"`      // percent of the times shown that were clicked
	Position    float64 `json:"position"` // the average place, 1 = first result
	posWeight   float64
}

func (n *gNum) add(d store.GDay) {
	n.Clicks += d.Clicks
	n.Impressions += d.Impressions
	n.posWeight += d.Position * float64(d.Impressions)
}

func (n *gNum) done() {
	n.CTR, n.Position = 0, 0
	if n.Impressions > 0 {
		n.CTR = math.Round(float64(n.Clicks)*1000/float64(n.Impressions)) / 10
		n.Position = math.Round(n.posWeight*10/float64(n.Impressions)) / 10
	}
}

type gPoint struct {
	Start int64 `json:"start"`
	gNum
}

type gRow struct {
	Name string `json:"name"`
	gNum
}

type googleOut struct {
	State    string   `json:"state"` // ok | off | no_property | error
	Error    string   `json:"error,omitempty"`
	Email    string   `json:"email,omitempty"`
	Property string   `json:"property,omitempty"`
	Seen     []string `json:"seen,omitempty"`

	From     string `json:"from,omitempty"`
	To       string `json:"to,omitempty"`
	Interval string `json:"interval,omitempty"` // day | week | month

	Totals         gNum     `json:"totals"`
	Previous       gNum     `json:"previous"`
	HasPrevious    bool     `json:"has_previous"` // something is kept from the period before
	Series         []gPoint `json:"series"`
	PreviousSeries []gPoint `json:"previous_series"`
	Countries      []gRow   `json:"countries"`
	Devices        []gRow   `json:"devices"`
	Types          []gRow   `json:"types"` // the kinds of search: web, image, video, news, discover, googleNews

	FirstDay string `json:"first_day,omitempty"` // what is kept: from this day
	LastDay  string `json:"last_day,omitempty"`  // to this one (Google's newest)
	// when Google's newest day starts in the site's time zone: the chart stops there
	LastStart int64  `json:"last_start,omitempty"`
	Synced    int64  `json:"synced,omitempty"`  // when Google was last read
	Only      string `json:"only,omitempty"`    // the one filter the chart follows: country:DE, device:Phone
	Partial   bool   `json:"partial,omitempty"` // other filters are set that Google's numbers cannot follow
	Demo      bool   `json:"demo,omitempty"`
}

// gsync is what is remembered about copying a site's numbers from Google.
type gsync struct {
	Property string `json:"property"`
	At       int64  `json:"at"`
	Full     bool   `json:"full"` // the 16 months Google keeps were read once
	Error    string `json:"error,omitempty"`
}

func (s *Server) gsyncGet(ctx context.Context, siteID int64) gsync {
	var g gsync
	if v, _, ok := s.store.CacheGet(ctx, "gsc:days:"+strconv.FormatInt(siteID, 10)); ok {
		_ = json.Unmarshal([]byte(v), &g)
	}
	return g
}

// googleSync copies a site's daily numbers from Google: everything Google
// still has the first time, the newest days after that. One at a time.
func (s *Server) googleSync(ctx context.Context, site *store.Site, a googleAccess, force bool) error {
	s.gsyncMu.Lock()
	defer s.gsyncMu.Unlock()
	state := s.gsyncGet(ctx, site.ID)
	if state.Property != a.Property {
		state = gsync{Property: a.Property}
	}
	if !force && state.At > 0 && time.Since(time.Unix(state.At, 0)) < googleStale && state.Error == "" {
		return nil // someone else just did it
	}
	// Google counts its days in Pacific time; a day too many at the end costs nothing
	today := time.Now().UTC()
	to := today.Format("2006-01-02")
	from := today.AddDate(0, 0, -googleFreshFor).Format("2006-01-02")
	if !state.Full {
		from = today.AddDate(0, -16, 1).Format("2006-01-02")
	}
	save := func(err error) error {
		state.At, state.Error = time.Now().Unix(), ""
		if err != nil {
			state.Error = err.Error()
		}
		b, _ := json.Marshal(state)
		_ = s.store.CachePut(ctx, "gsc:days:"+strconv.FormatInt(site.ID, 10), string(b))
		return err
	}
	toDays := func(rows []gsc.DayRow) []store.GDay {
		out := make([]store.GDay, 0, len(rows))
		for _, r := range rows {
			if r.Key == "" && r.Day == "" {
				continue
			}
			out = append(out, store.GDay{Day: r.Day, Name: r.Key, Clicks: int64(r.Clicks + 0.5), Impressions: int64(r.Impressions + 0.5), Position: r.Position})
		}
		return out
	}
	for _, typ := range gsc.Types {
		rows, err := s.gsc.Days(ctx, a.key, a.Property, from, to, typ, "", true)
		if err != nil {
			if typ == "web" {
				return save(err)
			}
			continue // not every property has every kind of search
		}
		if err := s.store.ReplaceGoogleDays(ctx, site.ID, "type", typ, from, to, toDays(rows)); err != nil {
			return save(err)
		}
	}
	for _, by := range []string{"country", "device"} {
		rows, err := s.gsc.Days(ctx, a.key, a.Property, from, to, "web", by, true)
		if err != nil {
			return save(err)
		}
		days := toDays(rows)
		kept := days[:0]
		for _, d := range days {
			if d.Name != "" { // a search Google cannot place has no country
				kept = append(kept, d)
			}
		}
		if err := s.store.ReplaceGoogleDays(ctx, site.ID, by, "", from, to, kept); err != nil {
			return save(err)
		}
	}
	state.Full = true
	return save(nil)
}

// googleFreshen makes sure a site's numbers are here: read at once when
// there are none yet, in the background when they are getting old.
func (s *Server) googleFreshen(ctx context.Context, site *store.Site, a googleAccess) gsync {
	state := s.gsyncGet(ctx, site.ID)
	switch {
	case state.Property == a.Property && state.Error != "" && time.Since(time.Unix(state.At, 0)) < 5*time.Minute:
		// Google just refused: not again on every look
	case state.Property != a.Property || !state.Full:
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
		_ = s.googleSync(sctx, site, a, false)
		cancel()
		return s.gsyncGet(ctx, site.ID)
	case time.Since(time.Unix(state.At, 0)) > googleStale:
		go func() {
			sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
			defer cancel()
			_ = s.googleSync(sctx, site, a, false)
		}()
	}
	return state
}

var gDevice = map[string]string{"Phone": "Phone", "Tablet": "Tablet", "Laptop": "Desktop", "Desktop": "Desktop"}

// gBuckets puts days into the chart's buckets (days, weeks or months) and
// adds them up.
func gBuckets(days []store.GDay, from, to time.Time, interval string, weekStart int) ([]gPoint, gNum) {
	b := bounds(from, to, interval, weekStart)
	pts := make([]gPoint, max(len(b)-1, 0))
	for i := range pts {
		pts[i].Start = b[i]
	}
	var tot gNum
	for _, d := range days {
		t, err := time.ParseInLocation("2006-01-02", d.Day, from.Location())
		if err != nil {
			continue
		}
		i := sort.Search(len(pts), func(i int) bool { return pts[i].Start > t.Unix() }) - 1
		if i < 0 {
			continue
		}
		pts[i].add(d)
		tot.add(d)
	}
	for i := range pts {
		pts[i].done()
	}
	tot.done()
	return pts, tot
}

// google is how a site did in Google's results over a range.
func (s *Server) google(ctx context.Context, site *store.Site, q store.Query, sp span) googleOut {
	out := googleOut{State: "off", Series: []gPoint{}, PreviousSeries: []gPoint{}, Countries: []gRow{}, Devices: []gRow{}, Types: []gRow{}}
	a := s.googleFor(ctx, site)
	if a.State == "off" && s.cfg.DemoData {
		return s.demoGoogle(site, sp)
	}
	out.State, out.Error, out.Email, out.Property, out.Seen = a.State, a.Error, a.Email, a.Property, a.Seen
	if a.State != "ok" {
		return out
	}
	state := s.googleFreshen(ctx, site, a)
	out.Synced = state.At
	out.FirstDay, out.LastDay = s.store.GoogleSpan(ctx, site.ID)
	if t, err := time.ParseInLocation("2006-01-02", out.LastDay, sp.From.Location()); err == nil {
		out.LastStart = t.Unix()
	}
	if out.FirstDay == "" && state.Error != "" {
		out.State, out.Error = "error", state.Error
		return out
	}
	// the chart follows one country or one device; nothing else Google's numbers can do
	kind, name := "type", "web"
	for _, f := range q.Filters {
		switch {
		case f.Dim == "country" && !f.Not && kind == "type":
			kind, name, out.Only = "country", strings.ToUpper(f.Value), "country:"+strings.ToUpper(f.Value)
		case f.Dim == "device" && !f.Not && kind == "type" && gDevice[f.Value] != "":
			kind, name, out.Only = "device", gDevice[f.Value], "device:"+gDevice[f.Value]
		case (f.Dim == "source" && f.Value == "Google" || f.Dim == "channel" && f.Value == "Search") && !f.Not:
			// the same people
		default:
			out.Partial = true
		}
	}
	st, _ := s.store.GetSettings(ctx, site.UserID)
	out.From, out.To, out.Interval = sp.FromDay, sp.ToDay, sp.Interval
	if out.Interval == "hour" {
		out.Interval = "day" // Google counts by the day
	}
	series := func(from, to time.Time) ([]gPoint, gNum) {
		days, _ := s.store.GoogleDays(ctx, site.ID, kind, name, from.Format("2006-01-02"), to.AddDate(0, 0, -1).Format("2006-01-02"))
		return gBuckets(days, from, to, out.Interval, st.WeekStart)
	}
	out.Series, out.Totals = series(sp.From, sp.To)
	out.PreviousSeries, out.Previous = series(sp.PFrom, sp.PTo)
	out.HasPrevious = out.FirstDay != "" && out.FirstDay < sp.FromDay
	rows := func(kind string) []gRow {
		list, _ := s.store.GoogleBreakdown(ctx, site.ID, kind, sp.FromDay, sp.ToDay)
		res := make([]gRow, 0, len(list))
		for _, d := range list {
			r := gRow{Name: d.Name}
			r.add(d)
			r.done()
			res = append(res, r)
		}
		return res
	}
	out.Countries, out.Devices = rows("country"), rows("device")
	for _, r := range rows("type") {
		if r.Clicks > 0 || r.Impressions > 0 {
			out.Types = append(out.Types, r)
		}
	}
	return out
}

func (s *Server) handleGoogle(w http.ResponseWriter, r *http.Request) {
	site, ok := s.mySite(w, r)
	if !ok {
		return
	}
	q, sp := s.queryFor(r, site)
	writeJSON(w, http.StatusOK, s.google(r.Context(), site, q, sp))
}

// handleGoogleRefresh reads Google again now, and starts a round of page checks.
func (s *Server) handleGoogleRefresh(w http.ResponseWriter, r *http.Request) {
	site, ok := s.mySite(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	a := s.googleFor(ctx, site)
	if a.State != "ok" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "state": a.State, "error": a.Error})
		return
	}
	s.kwForget()
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
	err := s.googleSync(sctx, site, a, true)
	cancel()
	go func() {
		pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
		defer cancel()
		s.googleCheckPages(pctx, site, a, googlePageRun, true)
	}()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "state": "error", "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- sitemaps ----

type sitemapsOut struct {
	State    string        `json:"state"`
	Error    string        `json:"error,omitempty"`
	Property string        `json:"property,omitempty"`
	Sitemaps []gsc.Sitemap `json:"sitemaps"`
	// sitemaps the site names in its robots.txt that Google was never given
	NotGiven []string `json:"not_given,omitempty"`
	Demo     bool     `json:"demo,omitempty"`
}

func (s *Server) googleSitemaps(ctx context.Context, site *store.Site) sitemapsOut {
	out := sitemapsOut{State: "off", Sitemaps: []gsc.Sitemap{}}
	a := s.googleFor(ctx, site)
	if a.State == "off" && s.cfg.DemoData {
		return demoSitemaps(site)
	}
	out.State, out.Error, out.Property = a.State, a.Error, a.Property
	if a.State != "ok" {
		return out
	}
	ck := "sm:" + a.Email + "|" + a.Property
	if e, ok := s.kwGet(ck); ok {
		return e.sitemaps
	}
	list, err := s.gsc.Sitemaps(ctx, a.key, a.Property)
	if err != nil {
		out.State, out.Error = "error", err.Error()
		return out
	}
	out.Sitemaps = list
	given := map[string]bool{}
	for _, m := range list {
		given[strings.TrimRight(m.Path, "/")] = true
	}
	for _, u := range robotsSitemaps(ctx, site.Domain) {
		if !given[strings.TrimRight(u, "/")] {
			out.NotGiven = append(out.NotGiven, u)
		}
	}
	s.kwPut(ck, kwEntry{sitemaps: out}, 30*time.Minute)
	return out
}

func (s *Server) handleGoogleSitemaps(w http.ResponseWriter, r *http.Request) {
	site, ok := s.mySite(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, s.googleSitemaps(ctx, site))
}

// fetchPublic reads a public address (up to limit bytes), unpacking gzip.
func fetchPublic(ctx context.Context, addr string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", sitemapAgent)
	res, err := sitemapHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %d", addr, res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, limit))
	if err != nil {
		return nil, err
	}
	if len(body) > 2 && body[0] == 0x1f && body[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		return io.ReadAll(io.LimitReader(zr, limit))
	}
	return body, nil
}

// robotsSitemaps are the sitemaps a site names in its robots.txt.
func robotsSitemaps(ctx context.Context, domain string) []string {
	body, err := fetchPublic(ctx, "https://"+domain+"/robots.txt", 512<<10)
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(body), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "sitemap") {
			continue
		}
		if u, err := url.Parse(strings.TrimSpace(v)); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && len(out) < 20 {
			out = append(out, u.String())
		}
	}
	return out
}

// readSitemap splits a sitemap file into the pages it lists and the other
// sitemaps it points to.
func readSitemap(body []byte) (pages, more []string) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	dec.Strict = false
	var in string // "sitemap" or "url": whose <loc> comes next
	for {
		tok, err := dec.Token()
		if err != nil {
			return
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch strings.ToLower(t.Name.Local) {
			case "sitemap", "url":
				in = strings.ToLower(t.Name.Local)
			case "loc":
				// only the page's own address: pictures and videos have a <loc> too
				if t.Name.Space != "" && !strings.Contains(t.Name.Space, "sitemaps.org") {
					continue
				}
				var loc string
				if err := dec.DecodeElement(&loc, &t); err != nil {
					return
				}
				loc = strings.TrimSpace(loc)
				if in == "sitemap" {
					more = append(more, loc)
				} else if in == "url" {
					pages = append(pages, loc)
				}
			}
		case xml.EndElement:
			if n := strings.ToLower(t.Name.Local); n == "sitemap" || n == "url" {
				in = ""
			}
		}
	}
}

// inProperty says whether Google's property covers an address.
func inProperty(property, addr string) bool {
	u, err := url.Parse(addr)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	if d, ok := strings.CutPrefix(property, "sc-domain:"); ok {
		h := strings.ToLower(u.Hostname())
		return h == d || strings.HasSuffix(h, "."+d)
	}
	return strings.HasPrefix(strings.ToLower(addr), strings.ToLower(property))
}

// sitemapPages are the pages a site's sitemaps list: the sitemaps Google
// was given, the ones in robots.txt, else the usual addresses.
func (s *Server) sitemapPages(ctx context.Context, site *store.Site, a googleAccess) ([]string, error) {
	var queue []string
	if list, err := s.gsc.Sitemaps(ctx, a.key, a.Property); err == nil {
		for _, m := range list {
			queue = append(queue, m.Path)
		}
	}
	queue = append(queue, robotsSitemaps(ctx, site.Domain)...)
	guess := len(queue) == 0
	if guess {
		queue = []string{"https://" + site.Domain + "/sitemap.xml", "https://" + site.Domain + "/sitemap-index.xml", "https://" + site.Domain + "/sitemap_index.xml"}
	}
	seenFile, seenPage := map[string]bool{}, map[string]bool{}
	var pages []string
	var firstErr error
	read := 0
	for len(queue) > 0 && read < sitemapMaxRead && len(pages) < googleMaxPages {
		f := queue[0]
		queue = queue[1:]
		if seenFile[f] {
			continue
		}
		seenFile[f] = true
		if u, err := url.Parse(f); err != nil || u.Host == "" {
			continue
		}
		read++
		body, err := fetchPublic(ctx, f, sitemapMaxFile)
		if err != nil {
			if firstErr == nil && !guess {
				firstErr = err
			}
			continue
		}
		ps, more := readSitemap(body)
		queue = append(queue, more...)
		for _, p := range ps {
			if !seenPage[p] && inProperty(a.Property, p) && len(p) < 2000 && len(pages) < googleMaxPages {
				seenPage[p] = true
				pages = append(pages, p)
			}
		}
	}
	if len(pages) == 0 {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, errors.New("no sitemap with pages was found for " + site.Domain)
	}
	return pages, nil
}

// ---- pages: in Google's index or not ----

// gpstate is what is remembered about checking a site's pages.
type gpstate struct {
	Listed int64  `json:"listed"`          // when the sitemaps were last read
	Error  string `json:"error,omitempty"` // why the last round stopped
	At     int64  `json:"at"`              // when the last round ran
}

func (s *Server) gpstateGet(ctx context.Context, siteID int64) gpstate {
	var g gpstate
	if v, _, ok := s.store.CacheGet(ctx, "gsc:pages:"+strconv.FormatInt(siteID, 10)); ok {
		_ = json.Unmarshal([]byte(v), &g)
	}
	return g
}

func (s *Server) gpstatePut(ctx context.Context, siteID int64, g gpstate) {
	b, _ := json.Marshal(g)
	_ = s.store.CachePut(ctx, "gsc:pages:"+strconv.FormatInt(siteID, 10), string(b))
}

func pagePath(addr string) string {
	if u, err := url.Parse(addr); err == nil && u.Host != "" {
		p := cleanPath(u)
		if u.RawQuery != "" {
			p += "?" + u.RawQuery
		}
		return p
	}
	return addr
}

// inspectPage asks Google about one page and keeps the answer.
func (s *Server) inspectPage(ctx context.Context, site *store.Site, a googleAccess, addr string) (*store.GPage, error) {
	res, err := s.gsc.Inspect(ctx, a.key, a.Property, addr)
	now := time.Now().Unix()
	if err != nil {
		_ = s.store.FailGooglePage(ctx, site.ID, addr, now, clip(err.Error(), 300))
		return nil, err
	}
	p := &store.GPage{URL: addr, Path: pagePath(addr), Checked: now, Verdict: res.Verdict, Indexed: res.Verdict == "PASS", Coverage: res.Coverage, Robots: res.Robots, Indexing: res.Indexing,
		Fetch: res.Fetch, Crawled: res.Crawled, CrawledAs: res.CrawledAs, GoogleCanonical: res.GoogleCanonical, UserCanonical: res.UserCanonical, Link: res.Link}
	for _, r := range res.Rich {
		p.Rich = append(p.Rich, store.GRich{Type: r.Type, Items: r.Items, Errors: r.Errors, Warnings: r.Warnings})
	}
	return p, s.store.SaveGooglePage(ctx, site.ID, p)
}

// stopsRound says whether an answer of Google's means the next page would
// fail the same way: the day's checks are used up, or the key may not ask.
func stopsRound(err error) bool {
	m := strings.ToLower(err.Error())
	for _, w := range []string{"quota", "rate limit", "permission", "not been used", "disabled", "could not be reached", "invalid_grant", "unauthenticated"} {
		if strings.Contains(m, w) {
			return true
		}
	}
	return false
}

// googleCheckPages reads the sitemaps (once a day) and asks Google about
// the pages whose answer is the oldest, a few at a time.
func (s *Server) googleCheckPages(ctx context.Context, site *store.Site, a googleAccess, limit int, relist bool) {
	if !s.gpagesMu.TryLock() {
		return
	}
	defer s.gpagesMu.Unlock()
	state := s.gpstateGet(ctx, site.ID)
	state.At, state.Error = time.Now().Unix(), ""
	if relist || time.Since(time.Unix(state.Listed, 0)) > 24*time.Hour {
		pages, err := s.sitemapPages(ctx, site, a)
		if err != nil {
			state.Error = err.Error()
		} else if err := s.store.SetGoogleSitemapPages(ctx, site.ID, pages); err == nil {
			state.Listed = time.Now().Unix()
		}
		s.gpstatePut(ctx, site.ID, state)
	}
	due, err := s.store.GooglePagesDue(ctx, site.ID, time.Now().Add(-googlePageKeep).Unix(), limit)
	if err != nil {
		return
	}
	for i, p := range due {
		if ctx.Err() != nil {
			return
		}
		if i > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(s.gpagePause):
			}
		}
		if _, err := s.inspectPage(ctx, site, a, p.URL); err != nil && stopsRound(err) {
			state.Error = err.Error()
			break
		}
	}
	s.gpstatePut(ctx, site.ID, state)
}

type gReason struct {
	Coverage string `json:"coverage"`
	Indexed  bool   `json:"indexed"`
	Pages    int    `json:"pages"`
}

type gRichSum struct {
	Type     string `json:"type"`
	Pages    int    `json:"pages"`
	Errors   int    `json:"errors"`   // pages where Google found a mistake in it
	Warnings int    `json:"warnings"` // pages with something that could be better
}

type gpagesOut struct {
	State      string        `json:"state"`
	Error      string        `json:"error,omitempty"`
	Property   string        `json:"property,omitempty"`
	Pages      []store.GPage `json:"pages"`
	Total      int           `json:"total"`
	Indexed    int           `json:"indexed"`
	NotIndexed int           `json:"not_indexed"`
	Waiting    int           `json:"waiting"` // not asked about yet
	Reasons    []gReason     `json:"reasons"` // Google's own words, most pages first
	Rich       []gRichSum    `json:"rich"`    // rich results found: Breadcrumbs, FAQ…
	Listed     int64         `json:"listed,omitempty"`
	RoundError string        `json:"round_error,omitempty"` // why the last round of checks stopped
	Demo       bool          `json:"demo,omitempty"`
}

func summarisePages(out *gpagesOut) {
	reasons, rich := map[string]*gReason{}, map[string]*gRichSum{}
	for i := range out.Pages {
		p := &out.Pages[i]
		p.Path = pagePath(p.URL)
		out.Total++
		switch {
		case p.Checked == 0 || p.Verdict == "" && p.Error != "":
			out.Waiting++
			continue
		case p.Indexed:
			out.Indexed++
		default:
			out.NotIndexed++
		}
		cov := p.Coverage
		if cov == "" {
			cov = "Google gave no reason"
		}
		k := cov + "|" + strconv.FormatBool(p.Indexed)
		if reasons[k] == nil {
			reasons[k] = &gReason{Coverage: cov, Indexed: p.Indexed}
		}
		reasons[k].Pages++
		for _, r := range p.Rich {
			if rich[r.Type] == nil {
				rich[r.Type] = &gRichSum{Type: r.Type}
			}
			rich[r.Type].Pages++
			if r.Errors > 0 {
				rich[r.Type].Errors++
			} else if r.Warnings > 0 {
				rich[r.Type].Warnings++
			}
		}
	}
	out.Reasons, out.Rich = []gReason{}, []gRichSum{}
	for _, r := range reasons {
		out.Reasons = append(out.Reasons, *r)
	}
	sort.Slice(out.Reasons, func(i, j int) bool {
		a, b := out.Reasons[i], out.Reasons[j]
		if a.Indexed != b.Indexed {
			return !a.Indexed // what is wrong comes first
		}
		if a.Pages != b.Pages {
			return a.Pages > b.Pages
		}
		return a.Coverage < b.Coverage
	})
	for _, r := range rich {
		out.Rich = append(out.Rich, *r)
	}
	sort.Slice(out.Rich, func(i, j int) bool {
		return out.Rich[i].Pages > out.Rich[j].Pages || out.Rich[i].Pages == out.Rich[j].Pages && out.Rich[i].Type < out.Rich[j].Type
	})
}

func (s *Server) googlePages(ctx context.Context, site *store.Site) gpagesOut {
	out := gpagesOut{State: "off", Pages: []store.GPage{}, Reasons: []gReason{}, Rich: []gRichSum{}}
	a := s.googleFor(ctx, site)
	if a.State == "off" && s.cfg.DemoData {
		return demoPages(site)
	}
	out.State, out.Error, out.Property = a.State, a.Error, a.Property
	if a.State != "ok" {
		return out
	}
	state := s.gpstateGet(ctx, site.ID)
	if state.At == 0 {
		// the first look: read the sitemaps now, start asking in the background
		lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		pages, err := s.sitemapPages(lctx, site, a)
		cancel()
		state.At = time.Now().Unix()
		if err != nil {
			state.Error = err.Error()
		} else if s.store.SetGoogleSitemapPages(ctx, site.ID, pages) == nil {
			state.Listed = time.Now().Unix()
		}
		s.gpstatePut(ctx, site.ID, state)
		go func() {
			pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
			defer cancel()
			s.googleCheckPages(pctx, site, a, googlePageRun, false)
		}()
	}
	pages, err := s.store.GooglePages(ctx, site.ID)
	if err != nil {
		out.State, out.Error = "error", "the pages could not be read"
		return out
	}
	out.Pages, out.Listed, out.RoundError = pages, state.Listed, state.Error
	summarisePages(&out)
	return out
}

func (s *Server) handleGooglePages(w http.ResponseWriter, r *http.Request) {
	site, ok := s.mySite(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.googlePages(r.Context(), site))
}

// handleGoogleCheckPage asks Google about one page now.
func (s *Server) handleGoogleCheckPage(w http.ResponseWriter, r *http.Request) {
	site, ok := s.mySite(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var in struct {
		URL string `json:"url"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "say which page")
		return
	}
	addr := strings.TrimSpace(in.URL)
	if strings.HasPrefix(addr, "/") {
		addr = "https://" + site.Domain + addr
	}
	a := s.googleFor(ctx, site)
	if a.State != "ok" {
		writeErr(w, http.StatusBadRequest, "Google Search is not connected for this site")
		return
	}
	if !inProperty(a.Property, addr) || len(addr) > 2000 {
		writeErr(w, http.StatusBadRequest, "that page is not part of "+site.Domain)
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	p, err := s.inspectPage(cctx, site, a, addr)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "Google said: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// googleRound keeps every connected site's numbers fresh and checks some
// of its pages; it runs each hour, also when nobody looks.
func (s *Server) googleRound(ctx context.Context) {
	if s.cfg.DemoData || !s.groundMu.TryLock() {
		return
	}
	defer s.groundMu.Unlock()
	sites, err := s.store.AllSites(ctx)
	if err != nil {
		return
	}
	for _, site := range sites {
		if ctx.Err() != nil {
			return
		}
		a := s.googleFor(ctx, site)
		if a.State != "ok" {
			continue
		}
		state := s.gsyncGet(ctx, site.ID)
		if state.Property != a.Property || !state.Full || time.Since(time.Unix(state.At, 0)) > googleStale {
			sctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			if err := s.googleSync(sctx, site, a, false); err != nil {
				s.log.Warn("google: the daily numbers could not be read", "site", site.Domain, "err", err)
			}
			cancel()
		}
		pctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		s.googleCheckPages(pctx, site, a, googlePageRun, false)
		cancel()
	}
}
