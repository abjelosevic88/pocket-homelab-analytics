package store

import (
	"context"
	"encoding/json"
)

// What Google Search Console says about a site, kept day by day (gsc_days)
// and page by page (gsc_pages).

// GDay is one day of a site in Google's results.
type GDay struct {
	Day         string
	Name        string
	Clicks      int64
	Impressions int64
	Position    float64 // the average place, weighted by how often the site was shown
}

// ReplaceGoogleDays swaps what is kept for a kind (and a name, "" = every
// name of the kind) between two days for the rows Google gave now.
func (s *Store) ReplaceGoogleDays(ctx context.Context, siteID int64, kind, name, from, to string, rows []GDay) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	del, args := `DELETE FROM gsc_days WHERE site_id = ? AND kind = ? AND day >= ? AND day <= ?`, []any{siteID, kind, from, to}
	if name != "" {
		del += ` AND name = ?`
		args = append(args, name)
	}
	if _, err := tx.ExecContext(ctx, del, args...); err != nil {
		return err
	}
	for _, r := range rows {
		n := r.Name
		if name != "" {
			n = name
		}
		if r.Day < from || r.Day > to {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO gsc_days (site_id, day, kind, name, clicks, impressions, position) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(site_id, kind, name, day) DO UPDATE SET clicks = excluded.clicks, impressions = excluded.impressions, position = excluded.position`,
			siteID, r.Day, kind, n, r.Clicks, r.Impressions, r.Position); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GoogleDays are the days kept for one kind and name, oldest first.
func (s *Store) GoogleDays(ctx context.Context, siteID int64, kind, name, from, to string) ([]GDay, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT day, clicks, impressions, position FROM gsc_days WHERE site_id = ? AND kind = ? AND name = ? AND day >= ? AND day <= ? ORDER BY day`,
		siteID, kind, name, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GDay{}
	for rows.Next() {
		d := GDay{Name: name}
		if err := rows.Scan(&d.Day, &d.Clicks, &d.Impressions, &d.Position); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GoogleBreakdown sums a kind by name between two days, most clicks first.
func (s *Store) GoogleBreakdown(ctx context.Context, siteID int64, kind, from, to string) ([]GDay, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT name, SUM(clicks), SUM(impressions), COALESCE(SUM(position * impressions) / NULLIF(SUM(impressions), 0), 0)
		FROM gsc_days WHERE site_id = ? AND kind = ? AND day >= ? AND day <= ? GROUP BY name ORDER BY 2 DESC, 3 DESC, name`, siteID, kind, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GDay{}
	for rows.Next() {
		var d GDay
		if err := rows.Scan(&d.Name, &d.Clicks, &d.Impressions, &d.Position); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GoogleSpan is the first and the newest day kept for a site's web search.
func (s *Store) GoogleSpan(ctx context.Context, siteID int64) (first, last string) {
	_ = s.DB.QueryRowContext(ctx, `SELECT COALESCE(MIN(day), ''), COALESCE(MAX(day), '') FROM gsc_days WHERE site_id = ? AND kind = 'type' AND name = 'web'`, siteID).Scan(&first, &last)
	return
}

// GRich is a kind of rich result Google found on a page.
type GRich struct {
	Type     string `json:"type"`
	Items    int    `json:"items"`
	Errors   int    `json:"errors,omitempty"`
	Warnings int    `json:"warnings,omitempty"`
}

// GPage is what Google makes of one page of a site.
type GPage struct {
	URL             string  `json:"url"`
	Path            string  `json:"path"`
	Source          string  `json:"source"`
	Checked         int64   `json:"checked"`
	Indexed         bool    `json:"indexed"`
	Verdict         string  `json:"-"`
	Coverage        string  `json:"coverage"`
	Robots          string  `json:"robots,omitempty"`
	Indexing        string  `json:"indexing,omitempty"`
	Fetch           string  `json:"fetch,omitempty"`
	Crawled         int64   `json:"crawled,omitempty"`
	CrawledAs       string  `json:"crawled_as,omitempty"`
	GoogleCanonical string  `json:"google_canonical,omitempty"`
	UserCanonical   string  `json:"user_canonical,omitempty"`
	Link            string  `json:"link,omitempty"`
	Rich            []GRich `json:"rich,omitempty"`
	Error           string  `json:"error,omitempty"`
}

// SetGoogleSitemapPages makes the pages of a site's sitemaps the ones that
// are checked: new ones wait for their first check, ones that left the
// sitemaps go (pages checked by hand stay).
func (s *Store) SetGoogleSitemapPages(ctx context.Context, siteID int64, urls []string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	keep := map[string]bool{}
	for _, u := range urls {
		keep[u] = true
		if _, err := tx.ExecContext(ctx, `INSERT INTO gsc_pages (site_id, url, source) VALUES (?, ?, 'sitemap') ON CONFLICT(site_id, url) DO UPDATE SET source = 'sitemap'`, siteID, u); err != nil {
			return err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT url FROM gsc_pages WHERE site_id = ? AND source = 'sitemap'`, siteID)
	if err != nil {
		return err
	}
	var gone []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			rows.Close()
			return err
		}
		if !keep[u] {
			gone = append(gone, u)
		}
	}
	rows.Close()
	for _, u := range gone {
		if _, err := tx.ExecContext(ctx, `DELETE FROM gsc_pages WHERE site_id = ? AND url = ?`, siteID, u); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SaveGooglePage keeps the answer of a check (the page is added when it is
// not known yet, as one checked by hand).
func (s *Store) SaveGooglePage(ctx context.Context, siteID int64, p *GPage) error {
	rich := ""
	if len(p.Rich) > 0 {
		b, _ := json.Marshal(p.Rich)
		rich = string(b)
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO gsc_pages (site_id, url, source, checked, verdict, coverage, robots, indexing, fetch, crawled, crawled_as, google_canonical, user_canonical, link, rich, error)
		VALUES (?, ?, 'asked', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(site_id, url) DO UPDATE SET checked = excluded.checked, verdict = excluded.verdict, coverage = excluded.coverage, robots = excluded.robots, indexing = excluded.indexing,
			fetch = excluded.fetch, crawled = excluded.crawled, crawled_as = excluded.crawled_as, google_canonical = excluded.google_canonical, user_canonical = excluded.user_canonical,
			link = excluded.link, rich = excluded.rich, error = excluded.error`,
		siteID, p.URL, p.Checked, p.Verdict, p.Coverage, p.Robots, p.Indexing, p.Fetch, p.Crawled, p.CrawledAs, p.GoogleCanonical, p.UserCanonical, p.Link, rich, p.Error)
	return err
}

// FailGooglePage notes that a check failed and keeps what was known before.
func (s *Store) FailGooglePage(ctx context.Context, siteID int64, url string, at int64, why string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE gsc_pages SET checked = ?, error = ? WHERE site_id = ? AND url = ?`, at, why, siteID, url)
	return err
}

const gpageCols = `url, source, checked, verdict, coverage, robots, indexing, fetch, crawled, crawled_as, google_canonical, user_canonical, link, rich, error`

func (s *Store) gpages(ctx context.Context, q string, args ...any) ([]GPage, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+gpageCols+` FROM gsc_pages `+q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GPage{}
	for rows.Next() {
		var p GPage
		var rich string
		if err := rows.Scan(&p.URL, &p.Source, &p.Checked, &p.Verdict, &p.Coverage, &p.Robots, &p.Indexing, &p.Fetch, &p.Crawled, &p.CrawledAs, &p.GoogleCanonical, &p.UserCanonical, &p.Link, &rich, &p.Error); err != nil {
			return nil, err
		}
		if rich != "" {
			_ = json.Unmarshal([]byte(rich), &p.Rich)
		}
		p.Indexed = p.Verdict == "PASS"
		out = append(out, p)
	}
	return out, rows.Err()
}

// GooglePages are a site's pages as Google sees them.
func (s *Store) GooglePages(ctx context.Context, siteID int64) ([]GPage, error) {
	return s.gpages(ctx, `WHERE site_id = ? ORDER BY url LIMIT 5000`, siteID)
}

// GooglePagesDue are the pages to ask Google about next: never checked
// first, then the ones checked longest ago (before the given time).
func (s *Store) GooglePagesDue(ctx context.Context, siteID, before int64, limit int) ([]GPage, error) {
	return s.gpages(ctx, `WHERE site_id = ? AND checked < ? ORDER BY checked, url LIMIT ?`, siteID, before, limit)
}
