package indexer

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type feedItem struct {
	Title     string `xml:"title"`
	GUID      string `xml:"guid"`
	Link      string `xml:"link"`
	Comments  string `xml:"comments"`
	PubDate   string `xml:"pubDate"`
	Enclosure []struct {
		URL    string `xml:"url,attr"`
		Length string `xml:"length,attr"`
		Type   string `xml:"type,attr"`
	} `xml:"enclosure"`
	Attrs []struct {
		Name  string `xml:"name,attr"`
		Value string `xml:"value,attr"`
	} `xml:"http://www.newznab.com/DTD/2010/feeds/attributes/ attr"`
}

func (it *feedItem) attr(name string) string {
	for _, a := range it.Attrs {
		if strings.EqualFold(a.Name, name) {
			return a.Value
		}
	}
	return ""
}

// ParseFeed reads a Newznab RSS response (NewznabRssParser). Items without a
// title or download URL are dropped, as upstream's IsValidRelease does.
func ParseFeed(body []byte) ([]Release, error) {
	if err := newznabError(body); err != nil {
		return nil, err
	}
	var doc struct {
		Items []feedItem `xml:"channel>item"`
	}
	dec := xml.NewDecoder(bytes.NewReader(body))
	dec.Strict = false
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("newznab feed: %w", err)
	}
	var out []Release
	for _, it := range doc.Items {
		r := Release{GUID: it.GUID, Title: strings.TrimSpace(it.Title), InfoURL: strings.TrimSuffix(it.Comments, "#comments")}
		for _, e := range it.Enclosure {
			if r.DownloadURL == "" || e.Type == "application/x-nzb" {
				r.DownloadURL = e.URL
				r.Size, _ = strconv.ParseInt(e.Length, 10, 64)
			}
		}
		if s, err := strconv.ParseInt(it.attr("size"), 10, 64); err == nil {
			r.Size = s
		}
		if r.Title == "" || r.DownloadURL == "" {
			continue
		}
		date := it.attr("usenetdate")
		if date == "" {
			date = it.PubDate
		}
		var err error
		if r.PublishDate, err = parseDate(date); err != nil {
			return nil, fmt.Errorf("item %q: %w", r.Title, err)
		}
		r.TvdbID, _ = strconv.Atoi(it.attr("tvdbid"))
		r.TvRageID, _ = strconv.Atoi(it.attr("rageid"))
		r.TmdbID, _ = strconv.Atoi(it.attr("tmdbid"))
		if n, err := strconv.Atoi(it.attr("imdb")); err == nil && n > 0 {
			r.ImdbID = fmt.Sprintf("tt%07d", n)
		}
		if it.attr("prematch") == "1" || it.attr("haspretime") == "1" {
			r.IndexerFlags |= FlagScene
		}
		if it.attr("nuked") == "1" {
			r.IndexerFlags |= FlagNuked
		}
		if it.attr("subs") != "" {
			r.IndexerFlags |= FlagSubtitles
		}
		for _, a := range it.Attrs {
			if strings.EqualFold(a.Name, "category") {
				if n, err := strconv.Atoi(strings.TrimSpace(a.Value)); err == nil {
					r.Categories = append(r.Categories, n)
				}
			}
			if strings.EqualFold(a.Name, "language") {
				for _, l := range strings.Split(a.Value, ",") {
					if l = strings.TrimSpace(l); l != "" {
						r.Languages = append(r.Languages, l)
					}
				}
			}
		}
		if r.GUID == "" {
			r.GUID = r.DownloadURL
		}
		out = append(out, r)
	}
	return out, nil
}

var dateLayouts = []string{time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST",
	time.RFC3339, "2006-01-02 15:04:05", "2 Jan 2006 15:04:05 -0700"}

func parseDate(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, l := range dateLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unparsable date %q", s)
}

// newznabErrorDoc reads a Newznab error document.
func newznabErrorDoc(body []byte) (code int, desc string, ok bool) {
	var doc struct {
		XMLName     xml.Name
		Code        string `xml:"code,attr"`
		Description string `xml:"description,attr"`
	}
	if err := xml.Unmarshal(body, &doc); err != nil || doc.XMLName.Local != "error" {
		return 0, "", false
	}
	code, _ = strconv.Atoi(doc.Code)
	return code, doc.Description, true
}

func newznabError(body []byte) error {
	if code, desc, ok := newznabErrorDoc(body); ok {
		return newznabFailure(code, desc)
	}
	return nil
}

// KeyMark stands for an indexer's API key in the links of stored and shown
// releases: indexers put the key in their links (apikey=, r=, the path).
const KeyMark = "{apikey}"

// HideKey replaces key in a link by KeyMark where it stands whole (not
// inside a longer word); WithKey puts it back.
func HideKey(u, key string) string {
	if key == "" {
		return u
	}
	u = hideWhole(u, key)
	if k := url.QueryEscape(key); k != key {
		u = hideWhole(u, k)
	}
	return u
}

func hideWhole(u, key string) string {
	word := func(i int) bool {
		if i < 0 || i >= len(u) {
			return false
		}
		c := u[i]
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
	}
	var b strings.Builder
	for i := 0; i < len(u); {
		j := strings.Index(u[i:], key)
		if j < 0 {
			b.WriteString(u[i:])
			break
		}
		j += i
		if !word(j-1) && !word(j+len(key)) {
			b.WriteString(u[i:j] + KeyMark)
		} else {
			b.WriteString(u[i : j+len(key)])
		}
		i = j + len(key)
	}
	return b.String()
}

// WithKey puts key back where HideKey took it out.
func WithKey(u, key string) string {
	return strings.ReplaceAll(u, KeyMark, url.QueryEscape(key))
}
