package records

import (
	"context"
	"slices"
	"testing"
)

// The pool reaches the record that shares the query's words; only term
// expansion reaches the record that shares nothing but the bridge term.
func TestExpansionRouteReachesRecordsOutsideThePools(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	if _, err := s.Put(ctx, PutRequest{Upsert: []Upsert{
		indexedRecord("seed", "erik hort was born in montreux", nil),
		indexedRecord("bridge", "rockland county includes montreux", nil),
		indexedRecord("noise", "weather report for tuesday", nil),
	}}); err != nil {
		t.Fatal(err)
	}
	if err := s.buildLexical(ctx); err != nil {
		t.Fatal(err)
	}
	query := func(policy *IndexPolicy) QueryResult {
		result, err := s.Query(ctx, indexRequest("erik hort birthplace", policy))
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if plain := query(&IndexPolicy{Version: 1, Lexical: true}); slices.Contains(plain.IDs, "bridge") {
		t.Fatalf("fixture reaches the bridge without expansion: %v", plain.IDs)
	}
	got := query(&IndexPolicy{Version: 1, Lexical: true, Expansion: true})
	if !slices.Contains(got.IDs, "seed") {
		t.Fatalf("expansion lost the pool's evidence: %v", got.IDs)
	}
	if !slices.Contains(got.IDs, "bridge") {
		t.Fatalf("expansion missed the bridge: %v", got.IDs)
	}
	if got.Index == nil || got.Index.Routes["expansion"] == 0 || got.Index.Routes["expansion+"] == 0 {
		t.Fatalf("expansion route not reported: %+v", got.Index)
	}
}

// An unbuilt lexical index is not an error: the route yields nothing and the
// pools keep their ranking until the index covers the selection.
func TestExpansionRouteWithoutTheIndexYieldsNothing(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	if _, err := s.Put(ctx, PutRequest{Upsert: []Upsert{
		indexedRecord("seed", "erik hort was born in montreux", nil),
		indexedRecord("bridge", "rockland county includes montreux", nil),
	}}); err != nil {
		t.Fatal(err)
	}
	result, err := s.Query(ctx, indexRequest("erik hort birthplace", &IndexPolicy{Version: 1, Lexical: true, Expansion: true}))
	if err != nil {
		t.Fatal(err)
	}
	if result.Index == nil || result.Index.Routes["expansion"] != 0 || result.Index.Routes["expansion+"] != 0 {
		t.Fatalf("unindexed expansion: %+v", result.Index)
	}
	if !slices.Contains(result.IDs, "seed") {
		t.Fatalf("pools must still rank: %v", result.IDs)
	}
}

// A record the pools returned is not expanded to again, and the round's
// records enter the final ranking exactly once.
func TestExpansionRouteSkipsVisitedOnce(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	if _, err := s.Put(ctx, PutRequest{Upsert: []Upsert{
		indexedRecord("seed", "atlas launch codename zephyr", nil),
		indexedRecord("first", "zephyr rocket stage", nil),
		indexedRecord("second", "zephyr guidance unit", nil),
		indexedRecord("third", "zephyr telemetry link", nil),
	}}); err != nil {
		t.Fatal(err)
	}
	if err := s.buildLexical(ctx); err != nil {
		t.Fatal(err)
	}
	result, err := s.Query(ctx, indexRequest("atlas launch", &IndexPolicy{Version: 1, Lexical: true, Expansion: true}))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.IDs) == 0 || result.IDs[0] != "seed" {
		t.Fatalf("the pool's evidence must still lead: %v", result.IDs)
	}
	seen := map[string]int{}
	for _, id := range result.IDs {
		seen[id]++
	}
	for id, count := range seen {
		if count != 1 {
			t.Fatalf("%s appears %d times: %v", id, count, result.IDs)
		}
	}
	if !slices.Contains(result.IDs, "first") || !slices.Contains(result.IDs, "second") || !slices.Contains(result.IDs, "third") {
		t.Fatalf("expansion missed the term's records: %v", result.IDs)
	}
}
