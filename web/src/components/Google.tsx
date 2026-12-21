// A site in Google's results, from Google Search Console: clicks and how
// often it was shown day by day, by country, device and kind of search,
// the sitemaps Google was given, and which pages are in its index.
import React, { useEffect, useState } from 'react'
import { api, V1 } from '../lib/api'
import type { GPage, GPages, GRow, GSitemaps, Google, Site } from '../lib/types'
import { countryName, delta, deviceIcon, flag, fmtNum, useView } from '../lib/analytics'
import { fmtDate } from '../lib/format'
import { Loading, Modal, errMsg, useToast } from './ui'
import { Icon } from './icons'
import { MainChart } from './MainChart'

type Metric = 'clicks' | 'impressions' | 'ctr' | 'position'
const METRICS: { key: Metric; label: string; hint: string; fmt: (v: number) => string; lower?: boolean }[] = [
  { key: 'clicks', label: 'Clicks', hint: 'How often someone clicked through to your site', fmt: fmtNum },
  { key: 'impressions', label: 'Times shown', hint: 'How often your site was in the results someone saw', fmt: fmtNum },
  { key: 'ctr', label: 'Click rate', hint: 'Clicks out of the times shown', fmt: v => `${v.toFixed(1)}%` },
  { key: 'position', label: 'Place', hint: 'Your average place in the results: 1 is the first result', fmt: v => (v ? v.toFixed(1) : '—'), lower: true },
]

const TABS = [
  { id: 'time', label: 'Over time' }, { id: 'countries', label: 'Countries' }, { id: 'devices', label: 'Devices' },
  { id: 'types', label: 'Kinds of search' }, { id: 'sitemaps', label: 'Sitemaps' }, { id: 'pages', label: 'Pages in Google' },
] as const
type Tab = typeof TABS[number]['id']

const TYPE_LABEL: Record<string, string> = { web: 'Web search', image: 'Images', video: 'Videos', news: 'News tab', discover: 'Discover', googleNews: 'Google News' }

const day = (ts?: number) => (ts ? fmtDate(new Date(ts * 1000).toISOString().slice(0, 10)) : '')
const property = (p?: string) => (p || '').replace(/^sc-domain:/, '').replace(/^https?:\/\//, '').replace(/\/$/, '')

/** The Google Search panel of a site's page; nothing until Google Search is connected (Search words says how). */
export function GoogleSearch({ site }: { site: Site }) {
  const view = useView()
  const { toast } = useToast()
  const [tab, setTab] = useState<Tab>('time')
  const [metric, setMetric] = useState<Metric>('clicks')
  const [data, setData] = useState<Google | null>(null)
  const [again, setAgain] = useState(0)
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    let live = true
    api.get<Google>(`${V1}/sites/${site.id}/google?${view.query}`).then(d => { if (live) setData(d) }).catch(() => { if (live) setData(null) })
    return () => { live = false }
  }, [site.id, view.query, again])
  if (!data || data.state !== 'ok') return null
  const refresh = async () => {
    setBusy(true)
    try {
      const r = await api.post<{ ok: boolean; error?: string }>(`${V1}/sites/${site.id}/google/refresh`)
      if (r.ok) { toast('Read from Google', 'ok'); setAgain(n => n + 1) } else toast(`Google said: ${r.error || 'no'}`, 'err')
    } catch (e) { toast(errMsg(e), 'err') } finally { setBusy(false) }
  }
  const m = METRICS.find(x => x.key === metric)!
  const any = data.totals.impressions > 0 || data.previous.impressions > 0
  const only = data.only?.startsWith('country:') ? countryName(data.only.slice(8)) : data.only?.slice(7)
  return (
    <section className="card panel panel-wide">
      <div className="panel-head">
        <h3><Icon name="search" size={15} />Google Search</h3>
        <div className="ptabs" role="tablist">
          {TABS.map(x => <button key={x.id} type="button" role="tab" aria-selected={x.id === tab} className={`ptab ${x.id === tab ? 'on' : ''}`} onClick={() => setTab(x.id)}>{x.label}</button>)}
        </div>
      </div>
      {tab === 'time' && <>
        <div className="kpis g-kpis">
          {METRICS.map(x => {
            const now = data.totals[x.key], before = data.previous[x.key]
            const d = data.has_previous && data.previous.impressions > 0 ? delta(now, before, x.lower) : null
            return (
              <button key={x.key} type="button" className={`kpi ${metric === x.key ? 'on' : ''}`} onClick={() => setMetric(x.key)} aria-pressed={metric === x.key} title={x.hint}>
                <span className="kpi-l">{x.label}</span>
                <span className="kpi-v tnum">{x.fmt(now)}</span>
                <span className={`kpi-d ${d ? (d.good ? 'good' : 'bad') : ''}`} title={d ? `Before: ${x.fmt(before)}` : 'Nothing is kept from the period before'}>{d ? <><Icon name={d.dir === 'up' ? 'trending-up' : d.dir === 'down' ? 'trending-down' : 'minus'} size={13} />{d.text}</> : <span className="muted">—</span>}</span>
              </button>
            )
          })}
        </div>
        {any
          ? <MainChart starts={data.series.map(p => p.start)} values={data.series.map(p => p[metric])} previous={data.has_previous ? data.previous_series.map(p => p[metric]) : undefined}
            interval={data.interval || 'day'} format={m.fmt} now={data.last_start || 0} label={m.label} tz={site.tz} height={210} />
          : <div className="rows rows-empty short muted small">Google has no numbers for these days yet. It runs two or three days behind, and a new site takes a while to show up.</div>}
      </>}
      {tab === 'countries' && <GList rows={data.countries} head="Country" empty="Google saw no searches from any country in this time."
        label={r => <><span className="flag">{flag(r.name)}</span>&nbsp;{countryName(r.name)}</>} onPick={r => view.addFilter('country', r.name)} pickTitle={r => `Only ${countryName(r.name)}`} />}
      {tab === 'devices' && <GList rows={data.devices} head="Searched on" empty="Google has no devices for this time."
        label={r => <><Icon name={deviceIcon(r.name)} size={14} className="muted" />&nbsp;{r.name === 'Desktop' ? 'Computer' : r.name}</>} />}
      {tab === 'types' && <GList rows={data.types} head="Kind of search" empty="Google has nothing for this time."
        label={r => TYPE_LABEL[r.name] || r.name} />}
      {tab === 'sitemaps' && <Sitemaps site={site} />}
      {tab === 'pages' && <Pages site={site} />}
      {tab !== 'sitemaps' && tab !== 'pages' && <p className="muted small kw-foot g-foot">
        {only && <>Only {only}. </>}{data.partial && <>The other filters above do not apply here. </>}
        From Google Search Console{data.first_day && <>, kept here since {fmtDate(data.first_day)}</>}. Google's newest day is {data.last_day ? fmtDate(data.last_day) : 'not here yet'}; it runs two or three days behind.
        {data.demo ? ' These are example numbers for the demo.' : <> <button type="button" className="linkish" disabled={busy} onClick={refresh}>{busy ? 'Reading…' : 'Read again'}</button></>}
      </p>}
    </section>
  )
}

/** One of the lists: a name, how often shown, the click rate, the place and the clicks. */
function GList({ rows, head, label, empty, onPick, pickTitle }: { rows: GRow[]; head: string; label: (r: GRow) => React.ReactNode; empty: string; onPick?: (r: GRow) => void; pickTitle?: (r: GRow) => string }) {
  const [all, setAll] = useState(false)
  if (!rows.length) return <div className="rows rows-empty short muted small">{empty}</div>
  const max = Math.max(1, ...rows.map(r => r.clicks))
  const shown = all ? rows : rows.slice(0, 10)
  return (
    <div className="rows kw wide g-list">
      <div className="rows-h"><span>{head}</span><span className="num" title="How often your site was in the results someone saw">Shown</span><span className="num us-hide" title="Clicks out of the times shown">Rate</span><span className="num" title="The average place in the results: 1 is the first result">Place</span><span className="num">Clicks</span></div>
      {shown.map(r => {
        const inner = <>
          <span className="rbar" style={{ width: `${(r.clicks / max) * 100}%` }} />
          <span className="rlabel ellipsis">{label(r)}</span>
          <span className="num muted tnum">{fmtNum(r.impressions)}</span>
          <span className="num muted tnum us-hide">{r.ctr.toFixed(1)}%</span>
          <span className="num muted tnum">{r.position ? r.position.toFixed(1) : '—'}</span>
          <span className="num tnum">{fmtNum(r.clicks)}</span>
        </>
        return onPick
          ? <button key={r.name} type="button" className="rrow" title={pickTitle?.(r)} onClick={() => onPick(r)}>{inner}</button>
          : <div key={r.name} className="rrow static">{inner}</div>
      })}
      {rows.length > 10 && <button type="button" className="panel-more" onClick={() => setAll(a => !a)}>{all ? 'Show fewer' : `Show all ${rows.length}`}<Icon name={all ? 'chevron-up' : 'chevron-down'} size={14} /></button>}
    </div>
  )
}

function useLoad<T>(path: string, again = 0): T | null {
  const [data, setData] = useState<T | null>(null)
  useEffect(() => {
    let live = true
    api.get<T>(path).then(d => { if (live) setData(d) }).catch(() => { if (live) setData(null) })
    return () => { live = false }
  }, [path, again])
  return data
}

// ---- sitemaps ----

function Sitemaps({ site }: { site: Site }) {
  const data = useLoad<GSitemaps>(`${V1}/sites/${site.id}/google/sitemaps`)
  if (!data) return <div className="rows rows-loading short"><Loading /></div>
  if (data.state !== 'ok') return <div className="rows rows-empty short muted small">Google did not answer{data.error ? `: ${data.error}` : ''}.</div>
  const missing = data.not_given?.length ? <p className="muted small sp-note g-foot"><Icon name="alert" size={13} /> Your robots.txt names {data.not_given.map((u, i) => <React.Fragment key={u}>{i > 0 && ', '}<code>{u}</code></React.Fragment>)}, but Google was never given {data.not_given.length > 1 ? 'them' : 'it'}. Add {data.not_given.length > 1 ? 'them' : 'it'} in Search Console → Sitemaps so new pages are found sooner.</p> : null
  if (!data.sitemaps.length) return <><div className="rows rows-empty short muted small">Google was not given a sitemap for this site. A sitemap lists your pages so Google finds new ones sooner.</div>{missing}</>
  return <>
    <div className="rows kw wide g-list">
      <div className="rows-h"><span>Sitemap</span><span className="num">Pages</span><span className="num g-date us-hide">Given</span><span className="num g-date">Google read it</span><span className="num g-state">State</span></div>
      {data.sitemaps.map(m => (
        <div key={m.path} className="rrow static">
          <span className="rlabel ellipsis" title={m.path}>{m.path.replace(/^https?:\/\//, '')}{m.index && <span className="muted">&nbsp;· a list of sitemaps</span>}</span>
          <span className="num tnum">{fmtNum(m.pages)}</span>
          <span className="num muted g-date us-hide">{day(m.submitted) || '—'}</span>
          <span className="num muted g-date">{day(m.downloaded) || '—'}</span>
          <span className="num g-state">{m.pending ? <span className="badge">Waiting</span> : m.errors ? <span className="badge danger">{m.errors} {m.errors === 1 ? 'error' : 'errors'}</span> : m.warnings ? <span className="badge warn">{m.warnings} {m.warnings === 1 ? 'warning' : 'warnings'}</span> : <span className="badge ok">Fine</span>}</span>
        </div>
      ))}
    </div>
    {missing}
    {data.demo && <p className="muted small kw-foot g-foot">These are example sitemaps for the demo.</p>}
  </>
}

// ---- pages: in Google's index or not ----

const FETCH: Record<string, string> = {
  SUCCESSFUL: 'Google could read it', SOFT_404: 'It looks like a “not found” page', NOT_FOUND: 'Not found (404)', BLOCKED_ROBOTS_TXT: 'robots.txt keeps Google out', ACCESS_DENIED: 'It asks for a sign-in (401)',
  SERVER_ERROR: 'The server failed (5xx)', REDIRECT_ERROR: 'The redirect did not work', ACCESS_FORBIDDEN: 'Google was refused (403)', BLOCKED_4XX: 'Google was refused (4xx)', INTERNAL_CRAWL_ERROR: 'Google failed to read it', INVALID_URL: 'Not a valid address',
}
const INDEXING: Record<string, string> = {
  INDEXING_ALLOWED: 'The page lets itself be listed', BLOCKED_BY_META_TAG: 'A noindex tag on the page keeps it out', BLOCKED_BY_HTTP_HEADER: 'A noindex header keeps it out', BLOCKED_BY_ROBOTS_TXT: 'robots.txt keeps it out',
}

function Pages({ site }: { site: Site }) {
  const { toast } = useToast()
  const [again, setAgain] = useState(0)
  const data = useLoad<GPages>(`${V1}/sites/${site.id}/google/pages`, again)
  const [pick, setPick] = useState('')
  const [all, setAll] = useState(false)
  const [open, setOpen] = useState<GPage | null>(null)
  const [ask, setAsk] = useState('')
  const [asking, setAsking] = useState(false)
  // while Google is still being asked, look again now and then
  useEffect(() => {
    if (!data || data.demo || !data.waiting || data.round_error) return
    const t = window.setTimeout(() => setAgain(n => n + 1), 15000)
    return () => window.clearTimeout(t)
  }, [data])
  if (!data) return <div className="rows rows-loading short"><Loading /></div>
  if (data.state !== 'ok') return <div className="rows rows-empty short muted small">Google did not answer{data.error ? `: ${data.error}` : ''}.</div>
  const check = async (addr: string) => {
    setAsking(true)
    try {
      const p = await api.post<GPage>(`${V1}/sites/${site.id}/google/pages/check`, { url: addr })
      setAsk(''); setAgain(n => n + 1); setOpen(p)
    } catch (e) { toast(errMsg(e), 'err') } finally { setAsking(false) }
  }
  const form = (
    <form className="g-check" onSubmit={e => { e.preventDefault(); if (ask.trim()) check(ask.trim()) }}>
      <input type="text" value={ask} onChange={e => setAsk(e.target.value)} placeholder="/a-page-of-your-site" aria-label="A page to ask Google about" />
      <button type="submit" className="btn sm" disabled={asking || !ask.trim() || data.demo}>{asking ? 'Asking Google…' : 'Ask Google'}</button>
    </form>
  )
  if (!data.total) return <>
    <div className="rows rows-empty short muted small">{data.round_error ? `The pages could not be listed: ${data.round_error}.` : 'No pages are known yet. They come from your sitemaps.'} You can ask about one page:</div>
    {form}
  </>
  const waiting = (p: GPage) => !p.checked || (!p.coverage && !!p.error)
  const groups = [
    ...data.reasons.map(r => ({ id: `${r.indexed ? 'in' : 'out'}:${r.coverage}`, label: r.coverage, indexed: r.indexed, n: r.pages, match: (p: GPage) => !waiting(p) && p.indexed === r.indexed && (p.coverage || 'Google gave no reason') === r.coverage })),
    ...(data.waiting ? [{ id: 'waiting', label: 'Not asked yet', indexed: null as boolean | null, n: data.waiting, match: waiting }] : []),
  ]
  const cur = groups.find(g => g.id === pick) || groups[0]
  const list = data.pages.filter(cur.match)
  const shown = all ? list : list.slice(0, 10)
  const max = Math.max(1, ...groups.map(g => g.n))
  return <>
    <p className="g-sum">
      <span><b className="tnum">{fmtNum(data.indexed)}</b> in Google</span>
      <span className={data.not_indexed ? 'bad' : ''}><b className="tnum">{fmtNum(data.not_indexed)}</b> not in Google</span>
      {data.waiting > 0 && <span className="muted"><b className="tnum">{fmtNum(data.waiting)}</b> not asked yet</span>}
      <span className="muted">of {fmtNum(data.total)} pages</span>
    </p>
    <div className="rb">
      <div className="pp-col">
        <div className="rows-h"><span>What Google says</span><span className="num">Pages</span></div>
        {groups.map(g => (
          <button key={g.id} type="button" className={`rrow ${g.id === cur.id ? 'picked' : ''}`} aria-pressed={g.id === cur.id} onClick={() => { setPick(g.id); setAll(false) }}>
            <span className={`rbar ${g.indexed ? 'goal' : ''}`} style={{ width: `${(g.n / max) * 100}%` }} />
            <span className="rlabel ellipsis" title={g.label}><Icon name={g.indexed === null ? 'clock' : g.indexed ? 'check-circle' : 'x-circle'} size={13} className={g.indexed === null ? 'muted' : g.indexed ? 'g-in' : 'g-out'} />&nbsp;{g.label}</span>
            <span className="num tnum">{fmtNum(g.n)}</span>
          </button>
        ))}
      </div>
      <div className="pp-col">
        <div className="rows-h"><span className="ellipsis">{cur.label}</span><span className="num g-date">Google read it</span></div>
        {shown.map(p => (
          <button key={p.url} type="button" className="rrow" title="What Google says about this page" onClick={() => setOpen(p)}>
            <span className="rlabel ellipsis" title={p.url}>{p.path}</span>
            <span className="num muted g-date">{day(p.crawled) || (p.checked ? 'never' : '—')}</span>
          </button>
        ))}
        {list.length > 10 && <button type="button" className="panel-more" onClick={() => setAll(a => !a)}>{all ? 'Show fewer' : `Show all ${list.length}`}<Icon name={all ? 'chevron-up' : 'chevron-down'} size={14} /></button>}
      </div>
    </div>
    {!!data.rich.length && <p className="muted small sp-note g-foot">Extras Google found on the pages: {data.rich.map((r, i) => <React.Fragment key={r.type}>{i > 0 && ', '}<b>{r.type}</b> on {fmtNum(r.pages)}{r.errors ? ` (${r.errors} with a mistake)` : r.warnings ? ` (${r.warnings} could be better)` : ''}</React.Fragment>)}.</p>}
    <p className="muted small kw-foot g-foot">
      {data.round_error ? <>The last round stopped: {data.round_error}. </> : data.waiting > 0 && !data.demo ? <>Google is being asked about the rest now, 50 pages an hour. </> : null}
      The pages come from your sitemaps; Google is asked about each one about once a week.{data.demo && ' These are example pages for the demo.'}
    </p>
    {form}
    {open && <PageSheet page={open} busy={asking} demo={!!data.demo} onAgain={() => check(open.url)} onClose={() => setOpen(null)} />}
  </>
}

function PageSheet({ page, busy, demo, onAgain, onClose }: { page: GPage; busy: boolean; demo: boolean; onAgain: () => void; onClose: () => void }) {
  const asked = !!page.checked && !(!page.coverage && page.error)
  const facts: [string, React.ReactNode][] = []
  if (asked) {
    facts.push(['Google says', page.coverage || 'nothing more'])
    facts.push(['Last read by Google', page.crawled ? `${day(page.crawled)}${page.crawled_as ? ` · as a ${page.crawled_as === 'MOBILE' ? 'phone' : 'computer'}` : ''}` : 'never'])
    if (page.fetch) facts.push(['Reading it', FETCH[page.fetch] || page.fetch.toLowerCase()])
    if (page.robots) facts.push(['robots.txt', page.robots === 'ALLOWED' ? 'lets Google in' : page.robots === 'DISALLOWED' ? 'keeps Google out' : page.robots.toLowerCase()])
    if (page.indexing) facts.push(['Listing', INDEXING[page.indexing] || page.indexing.toLowerCase()])
    if (page.google_canonical && page.google_canonical !== page.url) facts.push(['Google lists it as', <code key="g">{page.google_canonical}</code>])
    if (page.user_canonical && page.user_canonical !== page.url && page.user_canonical !== page.google_canonical) facts.push(['The page names itself', <code key="u">{page.user_canonical}</code>])
    for (const r of page.rich || []) facts.push([r.type, `${r.items} found${r.errors ? ` · ${r.errors} ${r.errors === 1 ? 'mistake' : 'mistakes'}` : ''}${r.warnings ? ` · ${r.warnings} could be better` : ''}`])
    facts.push(['Asked', day(page.checked)])
  }
  return (
    <Modal title={<span className="ellipsis">{page.path}</span>} onClose={onClose} footer={<>
      {page.link && <a className="btn" href={page.link} target="_blank" rel="noreferrer"><Icon name="external" size={15} />Open in Search Console</a>}
      <span className="spacer" />
      <button type="button" className="btn" disabled={busy || demo} onClick={onAgain}><Icon name="refresh" size={15} />{busy ? 'Asking Google…' : 'Ask Google again'}</button>
      <button type="button" className="btn primary" onClick={onClose}>Done</button>
    </>}>
      {asked && <div className={`callout ${page.indexed ? 'ok' : 'warn'}`}><Icon name={page.indexed ? 'check-circle' : 'alert'} size={16} /><span>{page.indexed ? 'This page is in Google: it can show up in the results.' : 'This page is not in Google: it cannot show up in the results.'}</span></div>}
      {!asked && <div className="callout"><Icon name="clock" size={16} /><span>{page.error ? `Google could not be asked: ${page.error}` : 'Google was not asked about this page yet.'}</span></div>}
      {asked && page.error && <p className="muted small">The last try failed ({page.error}); this is the answer before it.</p>}
      {!!facts.length && <dl className="g-facts">{facts.map(([k, v]) => <React.Fragment key={k}><dt>{k}</dt><dd>{v}</dd></React.Fragment>)}</dl>}
    </Modal>
  )
}
