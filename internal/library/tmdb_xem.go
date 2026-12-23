package library

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"time"

	"github.com/ratatosk-labs/yggdrasil/metadata"

	"ratatosk/internal/store"
	"ratatosk/internal/store/db"
)

// tmdbXem decides whether a TMDB series numbers its episodes as TheTVDB does,
// by XEM's list of the series' TVDB episodes. If so, the series is
// marked and gets XEM's scene numbering, as a TVDB series would; if not, any
// scene numbering is cleared. XEM not answering keeps the last state. It
// returns XEM's list when the series is on XEM and the check ran.
func (s *Service) tmdbXem(ctx context.Context, itemID int64, tvdbID int) (xem []metadata.XemNumber, same, ran bool) {
	if s.Xem == nil {
		return nil, false, false
	}
	if tvdbID > 0 {
		shows, err := s.Xem.XemShows(ctx)
		if err != nil || len(shows) == 0 {
			slog.Warn("xem series list unavailable", "err", err)
			return nil, false, false
		}
		if shows[tvdbID] {
			if xem, err = s.Xem.XemTvdbNumbers(ctx, tvdbID); err != nil {
				slog.Warn("xem numbering", "tvdb", tvdbID, "err", err)
				return nil, false, false
			}
			eps, err := s.Store.Q.ListEpisodes(ctx, itemID)
			if err != nil {
				return nil, false, false
			}
			same = TvdbNumbering(eps, xem)
		}
	}
	if err := s.Store.Q.SetTvdbNumbering(ctx, db.SetTvdbNumberingParams{TvdbNumbering: same, ID: itemID}); err != nil {
		slog.Warn("tvdb numbering", "item", itemID, "err", err)
		return nil, false, false
	}
	if same {
		s.updateXem(ctx, itemID, tvdbID)
	} else if err := s.Store.Q.ClearSceneNumbering(ctx, itemID); err != nil {
		slog.Warn("clear scene numbering", "item", itemID, "err", err)
	}
	return xem, same, true
}

// TvdbNumbering reports whether the episodes (a TMDB series') carry TheTVDB's
// numbers: every regular episode XEM lists in TVDB numbering exists with the
// same season and episode, and the same absolute number where both have one.
// Specials are left out (they rarely agree and scene numbering skips them).
func TvdbNumbering(eps []db.Episode, xem []metadata.XemNumber) bool {
	type key struct{ season, number int }
	abs := map[key]int64{}
	for _, e := range eps {
		if e.Season > 0 {
			abs[key{int(e.Season), int(e.Number)}] = e.Absolute.Int64
		}
	}
	checked := 0
	for _, x := range xem {
		if x.Season <= 0 {
			continue
		}
		a, ok := abs[key{x.Season, x.Episode}]
		if !ok || (x.Absolute > 0 && a > 0 && int64(x.Absolute) != a) {
			return false
		}
		checked++
	}
	return checked > 0
}

// OrderCheck is what ratatosk found about a TMDB series' episode order:
// episodes its episode group lacks, and an order to switch to.
type OrderCheck struct {
	Group string `json:"group,omitempty"` // the followed episode group's name, when it lacks episodes
	// Missing lists the aired regular episodes of TMDB's own order (in its
	// numbering) that the followed episode group lacks: ratatosk does not know
	// them, so they are never searched or grabbed.
	Missing []MissingEpisode `json:"missing,omitempty"`
	// Suggest is the order XEM confirms as TheTVDB's, when the followed one is not.
	Suggest *OrderSuggestion `json:"suggest,omitempty"`
}

type MissingEpisode struct {
	Season  int    `json:"season"`
	Number  int    `json:"number"`
	Title   string `json:"title,omitempty"`
	AirDate string `json:"airDate,omitempty"`
}

type OrderSuggestion struct {
	Group string `json:"group"` // "" for TMDB's own order
	Name  string `json:"name"`
	// Dismissed: an admin dismissed this suggestion (items.order_dismissed
	// names its group); a suggestion of another order shows again.
	Dismissed bool `json:"dismissed,omitempty"`
}

// ParseOrderCheck reads items.order_check, marking the suggestion dismissed
// when dismissed (items.order_dismissed) names its order.
func ParseOrderCheck(s string, dismissed sql.NullString) *OrderCheck {
	if s == "" {
		return nil
	}
	var c OrderCheck
	if json.Unmarshal([]byte(s), &c) != nil || (len(c.Missing) == 0 && c.Suggest == nil) {
		return nil
	}
	if c.Suggest != nil && dismissed.Valid && dismissed.String == c.Suggest.Group {
		c.Suggest.Dismissed = true
	}
	return &c
}

// ErrNoSuggestion is returned when dismissing an order suggestion a series does not have.
var ErrNoSuggestion = errors.New("no episode order is suggested for this series")

// DismissOrder dismisses the series' XEM order suggestion, or with dismiss
// false shows it again. The admin's choice, written to history.
func (s *Service) DismissOrder(ctx context.Context, a Actor, id int64, dismiss bool) error {
	it, err := s.Store.Q.GetItem(ctx, id)
	if err != nil {
		return err
	}
	c := ParseOrderCheck(it.OrderCheck, sql.NullString{})
	if dismiss && (c == nil || c.Suggest == nil) {
		return ErrNoSuggestion
	}
	return s.tx(ctx, func(q *db.Queries) error {
		v := sql.NullString{}
		data := map[string]any{"dismissed": dismiss}
		if dismiss {
			v = sql.NullString{String: c.Suggest.Group, Valid: true}
			data["order"] = c.Suggest.Name
		}
		if err := q.SetOrderDismissed(ctx, db.SetOrderDismissedParams{OrderDismissed: v, ID: id}); err != nil {
			return err
		}
		return s.history(ctx, q, a, "item.orderSuggestion", id, 0, 0, data)
	})
}

// GroupMissing lists the aired regular episodes of own (TMDB's own order)
// that group lacks, matched by TMDB episode id; group may number them as
// specials. Episodes airing after today are not counted: groups are edited by
// hand and seldom list them ahead.
func GroupMissing(own, group []metadata.Episode, today string) []MissingEpisode {
	in := map[int]bool{}
	for _, e := range group {
		in[e.TmdbID] = true
	}
	var out []MissingEpisode
	for _, e := range own {
		if e.Season > 0 && e.TmdbID != 0 && !in[e.TmdbID] && e.AirDate != "" && e.AirDate <= today {
			out = append(out, MissingEpisode{e.Season, e.Number, e.Title, e.AirDate})
		}
	}
	return out
}

// OrderCandidate is one order of a TMDB series, checked against XEM.
type OrderCandidate struct {
	Group   string // "" for TMDB's own order
	Name    string
	Regular int  // regular episodes
	Pass    bool // TvdbNumbering, and the group lacks no aired episode
}

var tvdbName = regexp.MustCompile(`(?i)tvdb`)

// PickOrder picks the order to suggest among cands (TMDB's own first, then
// the groups in TMDB's listing order): TMDB's own when it passes, else the
// passing group whose count of regular episodes is closest to XEM's, then
// one named after TheTVDB, then the first listed. ok is false when none passes.
func PickOrder(cands []OrderCandidate, xemRegular int) (OrderCandidate, bool) {
	var pass []OrderCandidate
	for _, c := range cands {
		if !c.Pass {
			continue
		}
		if c.Group == "" {
			return c, true
		}
		pass = append(pass, c)
	}
	if len(pass) == 0 {
		return OrderCandidate{}, false
	}
	named := func(c OrderCandidate) int {
		if tvdbName.MatchString(c.Name) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(pass, func(a, b OrderCandidate) int {
		return cmp.Or(cmp.Compare(abs(a.Regular-xemRegular), abs(b.Regular-xemRegular)), cmp.Compare(named(a), named(b)))
	})
	return pass[0], true
}

func abs(n int) int { return max(n, -n) }

func regular(eps []metadata.Episode) int {
	n := 0
	for _, e := range eps {
		if e.Season > 0 {
			n++
		}
	}
	return n
}

// asRows gives metadata episodes the shape TvdbNumbering compares.
func asRows(eps []metadata.Episode) []db.Episode {
	out := make([]db.Episode, 0, len(eps))
	for _, e := range eps {
		out = append(out, db.Episode{Season: int64(e.Season), Number: int64(e.Number), Absolute: store.NullInt(e.Absolute)})
	}
	return out
}

func (s *Service) today() string {
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	return now().UTC().Format(time.DateOnly)
}

// checkOrder updates a TMDB series' order check: what its episode group
// lacks, and, when XEM ran (xemRan) and its order does not have TheTVDB's
// numbers, the order that does. A failed lookup keeps the last check.
func (s *Service) checkOrder(ctx context.Context, itemID int64, xem []metadata.XemNumber, same, xemRan bool) {
	it, err := s.Store.Q.GetItem(ctx, itemID)
	if err != nil || it.Provider != TMDB || !it.TmdbID.Valid {
		return
	}
	id := int(it.TmdbID.Int64)
	own, err := s.TMDB.Series(ctx, id, "")
	if err != nil {
		slog.Warn("order check", "item", itemID, "err", err)
		return
	}
	today := s.today()
	var check OrderCheck
	if it.EpisodeGroup != "" {
		cur, err := s.TMDB.Series(ctx, id, it.EpisodeGroup)
		if err != nil {
			slog.Warn("order check", "item", itemID, "err", err)
			return
		}
		if check.Missing = GroupMissing(own.Episodes, cur.Episodes, today); len(check.Missing) > 0 {
			check.Group = it.EpisodeGroup
			if gs, err := s.TMDB.EpisodeGroups(ctx, id); err == nil {
				for _, g := range gs {
					if g.ID == it.EpisodeGroup {
						check.Group = g.Name
					}
				}
			}
		}
	}
	switch {
	case !xemRan: // XEM did not answer: keep the last suggestion
		if last := ParseOrderCheck(it.OrderCheck, sql.NullString{}); last != nil {
			check.Suggest = last.Suggest
		}
	case !same && len(xem) > 0:
		check.Suggest, err = s.suggestOrder(ctx, it, own, xem, today)
		if err != nil {
			slog.Warn("order check", "item", itemID, "err", err)
			return
		}
	}
	body := ""
	if len(check.Missing) > 0 || check.Suggest != nil {
		b, _ := json.Marshal(check)
		body = string(b)
	}
	if body != it.OrderCheck {
		if err := s.Store.Q.SetOrderCheck(ctx, db.SetOrderCheckParams{OrderCheck: body, ID: itemID}); err != nil {
			slog.Warn("order check", "item", itemID, "err", err)
		}
	}
}

// suggestOrder checks TMDB's own order and every episode group against XEM
// and returns the one to suggest, if it is not the series' own.
func (s *Service) suggestOrder(ctx context.Context, it db.Item, own *metadata.Series, xem []metadata.XemNumber, today string) (*OrderSuggestion, error) {
	id := int(it.TmdbID.Int64)
	groups, err := s.TMDB.EpisodeGroups(ctx, id)
	if err != nil {
		return nil, err
	}
	cands := []OrderCandidate{{Name: "TMDB's own", Regular: regular(own.Episodes), Pass: TvdbNumbering(asRows(own.Episodes), xem)}}
	orders := map[string][]metadata.Episode{"": own.Episodes}
	for _, g := range groups {
		m, err := s.TMDB.Series(ctx, id, g.ID)
		if err != nil {
			return nil, err
		}
		orders[g.ID] = m.Episodes
		cands = append(cands, OrderCandidate{Group: g.ID, Name: g.Name, Regular: regular(m.Episodes),
			Pass: TvdbNumbering(asRows(m.Episodes), xem) && len(GroupMissing(own.Episodes, m.Episodes, today)) == 0})
	}
	xemRegular := 0
	for _, x := range xem {
		if x.Season > 0 {
			xemRegular++
		}
	}
	c, ok := PickOrder(cands, xemRegular)
	cur, known := orders[it.EpisodeGroup]
	if !ok || c.Group == it.EpisodeGroup || (known && !Renumbers(cur, orders[c.Group])) {
		return nil, nil
	}
	return &OrderSuggestion{Group: c.Group, Name: c.Name}, nil
}

// Renumbers reports whether moving from order cur to order to gives an
// episode that is regular in both another season or number. An order that only
// makes regular episodes of ones cur keeps as specials or lacks (Attack on
// Titan's Final Chapters Specials: S00E36-37 on TMDB, S04E29-30 on TheTVDB) is
// not worth suggesting.
func Renumbers(cur, to []metadata.Episode) bool {
	type num struct{ season, number int }
	at := map[int]num{}
	for _, e := range cur {
		if e.Season > 0 && e.TmdbID != 0 {
			at[e.TmdbID] = num{e.Season, e.Number}
		}
	}
	for _, e := range to {
		if n, ok := at[e.TmdbID]; ok && e.Season > 0 && n != (num{e.Season, e.Number}) {
			return true
		}
	}
	return false
}

// sceneNumbering updates a series' scene numbering after its metadata synced
// without error: XEM for a TVDB series, the TMDB checks (tmdbXem, checkOrder)
// otherwise.
func (s *Service) sceneNumbering(ctx context.Context, err error, id int64, provider string, tvdbID int) {
	switch {
	case err != nil:
	case provider == TVDB:
		s.updateXem(ctx, id, tvdbID)
		if err := s.Store.Q.SetOrderCheck(ctx, db.SetOrderCheckParams{ID: id}); err != nil {
			slog.Warn("order check", "item", id, "err", err)
		}
	default:
		xem, same, ran := s.tmdbXem(ctx, id, tvdbID)
		s.checkOrder(ctx, id, xem, same, ran)
	}
}

// CheckTMDBNumbering runs the TMDB checks for every TMDB series: after a
// start, so series added before the checks existed get them, then daily, as
// XEM and episode groups change.
func (s *Service) CheckTMDBNumbering(ctx context.Context) error {
	items, err := s.Store.Q.ListSeriesByProvider(ctx, TMDB)
	if err != nil {
		return err
	}
	confirmed, flagged := 0, 0
	for _, it := range items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.sceneNumbering(ctx, nil, it.ID, TMDB, int(it.TvdbID.Int64))
		if it, err := s.Store.Q.GetItem(ctx, it.ID); err == nil {
			if it.TvdbNumbering {
				confirmed++
			}
			if it.OrderCheck != "" {
				flagged++
			}
		}
	}
	slog.Info("tmdb numbering", "series", len(items), "tvdb numbering", confirmed, "order checks", flagged)
	return nil
}
