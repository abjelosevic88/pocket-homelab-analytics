package server

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// googleWorld is a pretend Google (Search Console) and a pretend website
// with a robots.txt and sitemaps.
type googleWorld struct {
	keyFile   string
	queries   atomic.Int64
	inspected atomic.Int64
	fresh     atomic.Bool // the last day query asked for unfinished days too
}

func newGoogleWorld(t *testing.T, a *app) *googleWorld {
	t.Helper()
	g := &googleWorld{}
	pk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(pk)
	day := func(n int) string { return time.Now().UTC().AddDate(0, 0, -n).Format("2006-01-02") }

	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"access_token":"tok-1","expires_in":3600,"token_type":"Bearer"}`)
	})
	mux.HandleFunc("/sites", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"siteEntry":[{"siteUrl":"https://shop.test/","permissionLevel":"siteFullUser"}]}`)
	})
	mux.HandleFunc("/sites/", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.EscapedPath(), "https%3A%2F%2Fshop.test%2F") {
			http.Error(w, `{"error":{"message":"User does not have sufficient permission for site."}}`, 403)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/sitemaps") {
			io.WriteString(w, `{"sitemap":[{"path":"https://shop.test/sitemap-index.xml","lastSubmitted":"2026-11-01T10:00:00.000Z","lastDownloaded":"2026-12-19T08:00:00.000Z","isSitemapsIndex":true,"warnings":"1","errors":"0","contents":[{"type":"web","submitted":"3"},{"type":"image","submitted":"2"}]}]}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var in struct {
			Dimensions []string `json:"dimensions"`
			Type       string   `json:"type"`
			DataState  string   `json:"dataState"`
			StartRow   int      `json:"startRow"`
		}
		_ = json.Unmarshal(body, &in)
		if len(in.Dimensions) == 0 || in.Dimensions[0] != "date" {
			io.WriteString(w, `{"rows":[]}`)
			return
		}
		g.queries.Add(1)
		g.fresh.Store(in.DataState == "all")
		type row struct {
			Keys        []string `json:"keys"`
			Clicks      float64  `json:"clicks"`
			Impressions float64  `json:"impressions"`
			Position    float64  `json:"position"`
		}
		var rows []row
		switch {
		case in.Type == "discover" || in.Type == "googleNews":
			http.Error(w, `{"error":{"message":"this property has no such data"}}`, 400)
			return
		case in.Type == "image":
			rows = []row{{[]string{day(3)}, 1, 40, 12}}
		case in.Type != "":
			rows = nil
		case len(in.Dimensions) == 1:
			// 5 days ago: 10 clicks of 100 at place 4; 3 days ago: 30 of 300 at place 8; 40 days ago: 5 of 50 at place 2
			rows = []row{{[]string{day(40)}, 5, 50, 2}, {[]string{day(5)}, 10, 100, 4}, {[]string{day(3)}, 30, 300, 8}}
		case in.Dimensions[1] == "country":
			rows = []row{{[]string{day(5), "deu"}, 10, 100, 4}, {[]string{day(3), "deu"}, 10, 100, 8}, {[]string{day(3), "bih"}, 20, 200, 8}, {[]string{day(3), "zzz"}, 0, 3, 50}}
		case in.Dimensions[1] == "device":
			rows = []row{{[]string{day(5), "DESKTOP"}, 10, 100, 4}, {[]string{day(3), "MOBILE"}, 30, 300, 8}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"rows": rows})
	})
	mux.HandleFunc("/urlInspection/index:inspect", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			URL  string `json:"inspectionUrl"`
			Site string `json:"siteUrl"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		g.inspected.Add(1)
		if in.Site != "https://shop.test/" {
			http.Error(w, `{"error":{"message":"You do not own this site"}}`, 403)
			return
		}
		switch in.URL {
		case "https://shop.test/":
			io.WriteString(w, `{"inspectionResult":{"inspectionResultLink":"https://search.google.com/search-console/inspect?x=1","indexStatusResult":{"verdict":"PASS","coverageState":"Submitted and indexed","robotsTxtState":"ALLOWED","indexingState":"INDEXING_ALLOWED","lastCrawlTime":"2026-12-18T07:00:00Z","pageFetchState":"SUCCESSFUL","googleCanonical":"https://shop.test/","userCanonical":"https://shop.test/","crawledAs":"MOBILE"},"richResultsResult":{"verdict":"PASS","detectedItems":[{"richResultType":"Breadcrumbs","items":[{"name":"Home"},{"name":"x","issues":[{"issueMessage":"m","severity":"WARNING"}]}]}]}}}`)
		case "https://shop.test/cakes":
			io.WriteString(w, `{"inspectionResult":{"indexStatusResult":{"verdict":"NEUTRAL","coverageState":"Crawled - currently not indexed","robotsTxtState":"ALLOWED","pageFetchState":"SUCCESSFUL"}}}`)
		case "https://shop.test/broken":
			http.Error(w, `{"error":{"message":"Something odd happened"}}`, 500)
		default:
			io.WriteString(w, `{"inspectionResult":{"indexStatusResult":{"verdict":"NEUTRAL","coverageState":"URL is unknown to Google"}}}`)
		}
	})
	google := httptest.NewServer(mux)
	t.Cleanup(google.Close)
	a.s.gsc.API, a.s.gsc.InspectAPI, a.s.gpagePause = google.URL, google.URL, 0
	kf, _ := json.Marshal(map[string]string{"type": "service_account", "client_email": "reader@proj.iam.gserviceaccount.com", "token_uri": google.URL + "/token",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))})
	g.keyFile = string(kf)

	// the website: every host name leads to it
	site := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			io.WriteString(w, "User-agent: *\nAllow: /\nSitemap: https://shop.test/sitemap-index.xml\nsitemap: https://shop.test/extra.xml\n")
		case "/sitemap-index.xml":
			io.WriteString(w, `<?xml version="1.0"?><sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><sitemap><loc>https://shop.test/sitemap-0.xml</loc></sitemap></sitemapindex>`)
		case "/sitemap-0.xml":
			io.WriteString(w, `<?xml version="1.0"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:image="http://www.google.com/schemas/sitemap-image/1.1">
				<url><loc>https://shop.test/</loc><image:image><image:loc>https://shop.test/a.png</image:loc></image:image></url>
				<url><loc> https://shop.test/cakes </loc></url><url><loc>https://shop.test/broken</loc></url><url><loc>https://elsewhere.test/x</loc></url></urlset>`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(site.Close)
	old := sitemapHTTP
	sitemapHTTP = &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, site.Listener.Addr().String())
		},
	}}
	t.Cleanup(func() { sitemapHTTP = old })
	return g
}

func TestGoogleDays(t *testing.T) {
	a := newApp(t, nil)
	g := newGoogleWorld(t, a)
	shop := id(a.ok(a.alice, "POST", "/api/v1/sites", map[string]any{"domain": "shop.test"}))
	blog := id(a.ok(a.alice, "POST", "/api/v1/sites", map[string]any{"domain": "blog.test"}))

	if out := a.ok(a.alice, "GET", "/api/v1/sites/"+shop+"/google", nil); str(out, "state") != "off" {
		t.Fatalf("without a key: %v", out)
	}
	a.ok(a.alice, "PUT", "/api/v1/settings", map[string]any{"google_key": g.keyFile})
	if out := a.ok(a.alice, "GET", "/api/v1/sites/"+blog+"/google", nil); str(out, "state") != "no_property" {
		t.Fatalf("a site the key cannot read: %v", out)
	}

	// the first look copies what Google has: 6 kinds of search (2 refused), countries, devices
	out := a.ok(a.alice, "GET", "/api/v1/sites/"+shop+"/google?range=30d", nil)
	if str(out, "state") != "ok" || str(out, "property") != "https://shop.test/" {
		t.Fatalf("google: %v", out)
	}
	if n := g.queries.Load(); n != 8 || !g.fresh.Load() {
		t.Fatalf("asked Google %d times (fresh %v), want 8 with the unfinished days", n, g.fresh.Load())
	}
	tot := out["totals"].(map[string]any)
	// 40 clicks of 400: 10%; place = (4*100 + 8*300) / 400 = 7
	if num(tot, "clicks") != 40 || num(tot, "impressions") != 400 || num(tot, "ctr") != 10 || num(tot, "position") != 7 {
		t.Fatalf("totals: %v", tot)
	}
	// the 30 days before hold the day 40 days ago
	if prev := out["previous"].(map[string]any); num(prev, "clicks") != 5 || num(prev, "position") != 2 || out["has_previous"] != true {
		t.Fatalf("before: %v %v", prev, out["has_previous"])
	}
	series := out["series"].([]any)
	if len(series) != 30 {
		t.Fatalf("%d points, want 30", len(series))
	}
	var clicks float64
	for _, p := range series {
		clicks += num(p.(map[string]any), "clicks")
	}
	if clicks != 40 {
		t.Fatalf("the chart adds up to %v clicks", clicks)
	}
	countries := out["countries"].([]any)
	if len(countries) != 2 || str(countries[0].(map[string]any), "name") != "DE" && str(countries[0].(map[string]any), "name") != "BA" {
		t.Fatalf("countries: %v", countries)
	}
	for _, c := range countries {
		if m := c.(map[string]any); num(m, "clicks") != 20 {
			t.Fatalf("country: %v", m)
		}
	}
	if d := out["devices"].([]any); len(d) != 2 || str(d[0].(map[string]any), "name") != "Phone" || num(d[0].(map[string]any), "clicks") != 30 {
		t.Fatalf("devices: %v", d)
	}
	if ty := out["types"].([]any); len(ty) != 2 || str(ty[0].(map[string]any), "name") != "web" || str(ty[1].(map[string]any), "name") != "image" {
		t.Fatalf("kinds of search: %v", ty)
	}

	// asked again: from what is kept, Google is left alone
	a.ok(a.alice, "GET", "/api/v1/sites/"+shop+"/google?range=7d", nil)
	if n := g.queries.Load(); n != 8 {
		t.Fatalf("asked Google again: %d", n)
	}
	// one country: the chart follows it; a filter Google cannot follow is said
	de := a.ok(a.alice, "GET", "/api/v1/sites/"+shop+"/google?range=30d&f=country:DE&f=browser:Firefox", nil)
	if tot := de["totals"].(map[string]any); num(tot, "clicks") != 20 || num(tot, "position") != 6 || str(de, "only") != "country:DE" || de["partial"] != true {
		t.Fatalf("Germany only: %v", de)
	}
	// weeks
	if wk := a.ok(a.alice, "GET", "/api/v1/sites/"+shop+"/google?range=30d&interval=week", nil); len(wk["series"].([]any)) > 6 || str(wk, "interval") != "week" {
		t.Fatalf("by week: %v", wk["series"])
	}
	// someone else's site
	a.expect(404, a.bob, "GET", "/api/v1/sites/"+shop+"/google", nil)

	// "read Google again now" asks only for the newest days
	if r := a.ok(a.alice, "POST", "/api/v1/sites/"+shop+"/google/refresh", nil); r["ok"] != true {
		t.Fatalf("refresh: %v", r)
	}
	if n := g.queries.Load(); n != 16 {
		t.Fatalf("after a refresh Google was asked %d times", n)
	}
	// the day 40 days ago is older than what a refresh reads, and stays
	if out := a.ok(a.alice, "GET", "/api/v1/sites/"+shop+"/google?range=30d", nil); num(out["previous"].(map[string]any), "clicks") != 5 {
		t.Fatalf("older days were lost: %v", out["previous"])
	}
}

func TestGoogleSitemapsAndPages(t *testing.T) {
	a := newApp(t, nil)
	g := newGoogleWorld(t, a)
	shop := id(a.ok(a.alice, "POST", "/api/v1/sites", map[string]any{"domain": "shop.test"}))
	a.ok(a.alice, "PUT", "/api/v1/settings", map[string]any{"google_key": g.keyFile})

	sm := a.ok(a.alice, "GET", "/api/v1/sites/"+shop+"/google/sitemaps", nil)
	list := sm["sitemaps"].([]any)
	if str(sm, "state") != "ok" || len(list) != 1 {
		t.Fatalf("sitemaps: %v", sm)
	}
	if m := list[0].(map[string]any); str(m, "path") != "https://shop.test/sitemap-index.xml" || m["index"] != true || num(m, "pages") != 3 || num(m, "images") != 2 || num(m, "warnings") != 1 || num(m, "downloaded") == 0 {
		t.Fatalf("sitemap: %v", m)
	}
	// robots.txt names one Google was never given
	if ng := sm["not_given"].([]any); len(ng) != 1 || ng[0] != "https://shop.test/extra.xml" {
		t.Fatalf("not given to Google: %v", sm["not_given"])
	}

	// the first look reads the sitemaps (3 pages of the site, not the picture, not the other site) and starts asking
	pages := a.ok(a.alice, "GET", "/api/v1/sites/"+shop+"/google/pages", nil)
	if str(pages, "state") != "ok" || num(pages, "total") != 3 {
		t.Fatalf("pages: %v", pages)
	}
	for i := 0; i < 100 && g.inspected.Load() < 3; i++ {
		time.Sleep(50 * time.Millisecond)
	}
	// let the round finish writing
	for i := 0; i < 100; i++ {
		pages = a.ok(a.alice, "GET", "/api/v1/sites/"+shop+"/google/pages", nil)
		if num(pages, "indexed")+num(pages, "not_indexed") == 2 && num(pages, "waiting") == 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if num(pages, "indexed") != 1 || num(pages, "not_indexed") != 1 || num(pages, "waiting") != 1 {
		t.Fatalf("after the round: indexed %v, not %v, waiting %v", pages["indexed"], pages["not_indexed"], pages["waiting"])
	}
	by := map[string]map[string]any{}
	for _, p := range pages["pages"].([]any) {
		by[str(p.(map[string]any), "path")] = p.(map[string]any)
	}
	home := by["/"]
	if home["indexed"] != true || str(home, "coverage") != "Submitted and indexed" || num(home, "crawled") == 0 || str(home, "crawled_as") != "MOBILE" || !strings.Contains(str(home, "link"), "search-console") {
		t.Fatalf("home page: %v", home)
	}
	if rich := home["rich"].([]any)[0].(map[string]any); str(rich, "type") != "Breadcrumbs" || num(rich, "items") != 2 || num(rich, "warnings") != 1 {
		t.Fatalf("rich results: %v", home["rich"])
	}
	if by["/cakes"]["indexed"] != false || str(by["/cakes"], "coverage") != "Crawled - currently not indexed" || str(by["/broken"], "error") == "" {
		t.Fatalf("cakes %v, broken %v", by["/cakes"], by["/broken"])
	}
	// what is wrong comes first
	reasons := pages["reasons"].([]any)
	if len(reasons) != 2 || str(reasons[0].(map[string]any), "coverage") != "Crawled - currently not indexed" {
		t.Fatalf("reasons: %v", reasons)
	}
	if rich := pages["rich"].([]any); len(rich) != 1 || num(rich[0].(map[string]any), "warnings") != 1 {
		t.Fatalf("rich summary: %v", rich)
	}

	// one page by hand: kept; a page of another site: refused
	one := a.ok(a.alice, "POST", "/api/v1/sites/"+shop+"/google/pages/check", map[string]any{"url": "/new-page"})
	if str(one, "coverage") != "URL is unknown to Google" || one["indexed"] != false {
		t.Fatalf("one page: %v", one)
	}
	a.expect(400, a.alice, "POST", "/api/v1/sites/"+shop+"/google/pages/check", map[string]any{"url": "https://elsewhere.test/x"})
	a.expect(404, a.bob, "POST", "/api/v1/sites/"+shop+"/google/pages/check", map[string]any{"url": "/"})
	if pages = a.ok(a.alice, "GET", "/api/v1/sites/"+shop+"/google/pages", nil); num(pages, "total") != 4 {
		t.Fatalf("with the page asked by hand: %v", pages["total"])
	}
}

func TestSitemapParts(t *testing.T) {
	pages, more := readSitemap([]byte(`<urlset><url><loc>https://a.test/1</loc></url><url><loc>https://a.test/2</loc><lastmod>2026-01-01</lastmod></url></urlset>`))
	if len(pages) != 2 || len(more) != 0 || pages[1] != "https://a.test/2" {
		t.Fatalf("pages %v, more %v", pages, more)
	}
	for prop, want := range map[string]bool{"sc-domain:a.test": true, "https://a.test/": true, "https://a.test/blog/": false, "https://www.a.test/": false} {
		if got := inProperty(prop, "https://a.test/shop/x"); got != want {
			t.Errorf("%s covers https://a.test/shop/x = %v, want %v", prop, got, want)
		}
	}
	if !inProperty("sc-domain:a.test", "https://www.a.test/x") || inProperty("sc-domain:a.test", "https://nota.test/x") {
		t.Error("a domain property covers its subdomains and nothing else")
	}
}
