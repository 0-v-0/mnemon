package records

import (
	"context"
	"math"
	"slices"
	"strings"
)

// Term expansion follows SAG2's local hypergraph (arXiv:2610.22588, §3.1):
// the best-scored seeds supply the terms that retrieve records the candidate
// pool never reached, each term through its own lexical list, interleaved so
// that one term cannot fill the round. The paper's decision model scores the
// seeds and the next pool; here the caller owns that judgement (the memory
// read's Jev pass), so this route only expands from the fused seeds.
const (
	expansionSeeds   = 10 // K: the best-scored records whose terms are activated
	expansionTerms   = 20 // terms activated in one round
	expansionPerTerm = 50 // candidates one term's list may contribute
)

// activation is one term's expansion priority: the strongest seed it came
// from, weighted by that seed's score, the term's frequency in it and the
// term's rarity in the selection.
type activation struct {
	term  string
	score float64
	order int
}

// expansionRoute returns the records the activated terms retrieve, interleaved
// as the paper's Eq. 4 interleaves one list per term, and nothing when the
// lexical index cannot serve the selection (the caller keeps base ranking).
// visited holds the records the pools already returned; they are not expanded
// to again, and at most limit records come back.
func (s *Store) expansionRoute(ctx context.Context, index *derivedIndex, v *querySelection, seeds []scored, visited map[string]bool, query string, limit int) ([]string, error) {
	if len(seeds) == 0 || len(index.docs) == 0 || limit <= 0 {
		return nil, nil
	}
	best := 0.0
	texts := map[string]string{}
	wanted := make(map[string]bool, len(seeds))
	for _, seed := range seeds {
		wanted[seed.id] = true
		best = math.Max(best, seed.score)
	}
	for _, r := range index.docs {
		if wanted[r.ID] {
			texts[r.ID] = r.SearchText
		}
	}
	if best <= 0 {
		return nil, nil
	}
	exclude := map[string]bool{}
	for _, token := range Tokens(query) {
		exclude[token] = true
	}
	activated := map[string]*activation{}
	order := []string{}
	for _, seed := range seeds {
		// The seed weight of Eq. 2: the best seed keeps 1, the others 0.5–1.
		weight := 0.5 + 0.5*seed.score/best
		counts := map[string]int{}
		for _, token := range Tokens(texts[seed.id]) {
			counts[token]++
		}
		for token, count := range counts {
			if !feedbackToken(token, exclude) {
				continue
			}
			df := len(index.words[token])
			if df == 0 {
				continue
			}
			score := weight * (1 + math.Log(float64(count))) *
				jsLog(1+float64(len(index.docs))/(float64(df)+0.5))
			term := activated[token]
			if term == nil {
				activated[token] = &activation{term: token, score: score, order: len(order)}
				order = append(order, token)
			} else if score > term.score {
				term.score = score
			}
		}
	}
	terms := make([]*activation, 0, len(order))
	for _, token := range order {
		terms = append(terms, activated[token])
	}
	slices.SortFunc(terms, func(a, b *activation) int {
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		return a.order - b.order
	})
	terms = terms[:min(expansionTerms, len(terms))]
	lists := make([][]string, 0, len(terms))
	for _, term := range terms {
		ids, ready, err := s.termList(ctx, v, term.term, expansionPerTerm)
		if err != nil {
			return nil, err
		}
		if !ready {
			// The index no longer covers the selection: expand on the next
			// query rather than against a partial index.
			return nil, nil
		}
		if len(ids) != 0 {
			lists = append(lists, ids)
		}
	}
	// Eq. 4's interleaving: the first candidate of every term, then the
	// second, and so on, so that a frequent term cannot take the round.
	route := []string{}
	seen := make(map[string]bool, len(visited)+limit)
	for id := range visited {
		seen[id] = true
	}
	for depth := 0; len(route) < limit; depth++ {
		progress := false
		for _, list := range lists {
			if depth >= len(list) {
				continue
			}
			progress = true
			id := list[depth]
			if seen[id] {
				continue
			}
			seen[id] = true
			route = append(route, id)
			if len(route) == limit {
				break
			}
		}
		if !progress {
			break
		}
	}
	return route, nil
}

// termList is one activated term's own lexical list: SQLite's bm25 over the
// inverted index, as native_bm25 ranks a query, but for this term alone.
func (s *Store) termList(ctx context.Context, v *querySelection, term string, limit int) ([]string, bool, error) {
	if !s.fts || !v.ready {
		s.wakeLexical()
		return nil, false, nil
	}
	if len(term) > 32768 {
		return nil, false, nil
	}
	rows, err := s.readDB().QueryContext(ctx,
		`SELECT rowid FROM lexical_fts WHERE lexical_fts MATCH ? ORDER BY bm25(lexical_fts), rowid`,
		`"`+strings.ReplaceAll(term, `"`, `""`)+`"`)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var version int64
		if err := rows.Scan(&version); err != nil {
			return nil, false, err
		}
		if i, ok := v.wanted[version]; ok {
			ids = append(ids, v.docs[i].ID)
			if len(ids) == limit {
				break
			}
		}
	}
	return ids, true, rows.Err()
}
