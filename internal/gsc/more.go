package gsc

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// What Search Console knows beyond the search words: the numbers day by
// day, the sitemaps it was given, and what it makes of one page.

// inspectAPI is where pages are inspected (another host than the rest).
const inspectAPI = "https://searchconsole.googleapis.com/v1"

// Types are the kinds of search Google counts apart.
var Types = []string{"web", "image", "video", "news", "discover", "googleNews"}

// DayRow is one day of a property (of one country or device when asked by
// one). Position is the average place that day, not rounded.
type DayRow struct {
	Day         string // YYYY-MM-DD, Google's day (Pacific time)
	Key         string // "" | the country (two letters) | Desktop, Phone, Tablet
	Clicks      float64
	Impressions float64
	Position    float64
}

var deviceName = map[string]string{"DESKTOP": "Desktop", "MOBILE": "Phone", "TABLET": "Tablet"}

// Days reads a property day by day for one kind of search: the totals
// (by = ""), or split by "country" or "device". Fresh also takes the last
// days Google has not finished counting.
func (c *Client) Days(ctx context.Context, k *Key, property, from, to, typ, by string, fresh bool) ([]DayRow, error) {
	dims := []string{"date"}
	if by != "" {
		dims = append(dims, by)
	}
	const page = 5000
	rows := []DayRow{}
	for start := 0; start < 200000; start += page {
		in := map[string]any{"startDate": from, "endDate": to, "dimensions": dims, "rowLimit": page, "startRow": start}
		if typ != "" && typ != "web" {
			in["type"] = typ
		}
		if fresh {
			in["dataState"] = "all"
		}
		var out struct {
			Rows []struct {
				Keys        []string `json:"keys"`
				Clicks      float64  `json:"clicks"`
				Impressions float64  `json:"impressions"`
				Position    float64  `json:"position"`
			} `json:"rows"`
		}
		if err := c.call(ctx, k, http.MethodPost, "/sites/"+url.QueryEscape(property)+"/searchAnalytics/query", in, &out); err != nil {
			return nil, err
		}
		for _, r := range out.Rows {
			if len(r.Keys) != len(dims) {
				continue
			}
			row := DayRow{Day: r.Keys[0], Clicks: r.Clicks, Impressions: r.Impressions, Position: r.Position}
			switch by {
			case "country":
				row.Key = Country2(r.Keys[1])
			case "device":
				if row.Key = deviceName[strings.ToUpper(r.Keys[1])]; row.Key == "" {
					row.Key = r.Keys[1]
				}
			}
			rows = append(rows, row)
		}
		if len(out.Rows) < page {
			break
		}
	}
	return rows, nil
}

// Sitemap is a sitemap Google was given for a property.
type Sitemap struct {
	Path       string `json:"path"`
	Index      bool   `json:"index,omitempty"`      // a list of other sitemaps
	Pending    bool   `json:"pending,omitempty"`    // Google has not read it yet
	Submitted  int64  `json:"submitted,omitempty"`  // when it was given to Google (Unix)
	Downloaded int64  `json:"downloaded,omitempty"` // when Google last read it
	Errors     int64  `json:"errors"`
	Warnings   int64  `json:"warnings"`
	Pages      int64  `json:"pages"`            // addresses in it
	Images     int64  `json:"images,omitempty"` // pictures and videos named in it
	Videos     int64  `json:"videos,omitempty"`
}

func unix(s string) int64 {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Unix()
	}
	return 0
}

func atoi(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }

// Sitemaps lists the sitemaps of a property.
func (c *Client) Sitemaps(ctx context.Context, k *Key, property string) ([]Sitemap, error) {
	var out struct {
		Sitemap []struct {
			Path           string `json:"path"`
			LastSubmitted  string `json:"lastSubmitted"`
			LastDownloaded string `json:"lastDownloaded"`
			IsPending      bool   `json:"isPending"`
			IsIndex        bool   `json:"isSitemapsIndex"`
			Warnings       string `json:"warnings"`
			Errors         string `json:"errors"`
			Contents       []struct {
				Type      string `json:"type"`
				Submitted string `json:"submitted"`
			} `json:"contents"`
		} `json:"sitemap"`
	}
	if err := c.call(ctx, k, http.MethodGet, "/sites/"+url.QueryEscape(property)+"/sitemaps", nil, &out); err != nil {
		return nil, err
	}
	list := make([]Sitemap, 0, len(out.Sitemap))
	for _, s := range out.Sitemap {
		m := Sitemap{Path: s.Path, Index: s.IsIndex, Pending: s.IsPending, Submitted: unix(s.LastSubmitted), Downloaded: unix(s.LastDownloaded), Errors: atoi(s.Errors), Warnings: atoi(s.Warnings)}
		for _, ct := range s.Contents {
			switch ct.Type {
			case "web":
				m.Pages += atoi(ct.Submitted)
			case "image":
				m.Images += atoi(ct.Submitted)
			case "video":
				m.Videos += atoi(ct.Submitted)
			}
		}
		list = append(list, m)
	}
	return list, nil
}

// Rich is one kind of rich result Google found on a page (Breadcrumbs,
// FAQ, Products…) and how many problems it has with it.
type Rich struct {
	Type     string `json:"type"`
	Items    int    `json:"items"`
	Errors   int    `json:"errors,omitempty"`
	Warnings int    `json:"warnings,omitempty"`
}

// Inspection is what Google makes of one page.
type Inspection struct {
	Verdict         string // PASS = in Google's index | NEUTRAL, FAIL, PARTIAL = not
	Coverage        string // Google's own words: "Submitted and indexed", "Crawled - currently not indexed"…
	Robots          string // ALLOWED | DISALLOWED
	Indexing        string // INDEXING_ALLOWED | BLOCKED_BY_META_TAG…
	Fetch           string // SUCCESSFUL | SOFT_404 | NOT_FOUND | REDIRECT_ERROR…
	Crawled         int64  // when Google last read it (Unix), 0 = never
	CrawledAs       string // DESKTOP | MOBILE
	GoogleCanonical string // the address Google keeps for this page
	UserCanonical   string // the address the page names itself
	Link            string // this page's report in Search Console
	Rich            []Rich
}

// Inspect asks Google about one page of a property.
func (c *Client) Inspect(ctx context.Context, k *Key, property, page string) (*Inspection, error) {
	var out struct {
		Result struct {
			Link  string `json:"inspectionResultLink"`
			Index struct {
				Verdict         string `json:"verdict"`
				Coverage        string `json:"coverageState"`
				Robots          string `json:"robotsTxtState"`
				Indexing        string `json:"indexingState"`
				LastCrawl       string `json:"lastCrawlTime"`
				Fetch           string `json:"pageFetchState"`
				GoogleCanonical string `json:"googleCanonical"`
				UserCanonical   string `json:"userCanonical"`
				CrawledAs       string `json:"crawledAs"`
			} `json:"indexStatusResult"`
			Rich struct {
				Detected []struct {
					Type  string `json:"richResultType"`
					Items []struct {
						Issues []struct {
							Severity string `json:"severity"`
						} `json:"issues"`
					} `json:"items"`
				} `json:"detectedItems"`
			} `json:"richResultsResult"`
		} `json:"inspectionResult"`
	}
	in := map[string]any{"inspectionUrl": page, "siteUrl": property, "languageCode": "en-US"}
	base := c.InspectAPI
	if base == "" {
		base = inspectAPI
	}
	if err := c.callURL(ctx, k, http.MethodPost, strings.TrimRight(base, "/")+"/urlInspection/index:inspect", in, &out); err != nil {
		return nil, err
	}
	ix := out.Result.Index
	res := &Inspection{Verdict: ix.Verdict, Coverage: ix.Coverage, Robots: ix.Robots, Indexing: ix.Indexing, Fetch: ix.Fetch, Crawled: unix(ix.LastCrawl),
		CrawledAs: ix.CrawledAs, GoogleCanonical: ix.GoogleCanonical, UserCanonical: ix.UserCanonical, Link: out.Result.Link}
	for _, d := range out.Result.Rich.Detected {
		r := Rich{Type: d.Type, Items: len(d.Items)}
		for _, it := range d.Items {
			for _, is := range it.Issues {
				if is.Severity == "ERROR" {
					r.Errors++
				} else {
					r.Warnings++
				}
			}
		}
		res.Rich = append(res.Rich, r)
	}
	return res, nil
}
