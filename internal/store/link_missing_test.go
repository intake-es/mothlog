package store

import (
	"context"
	"testing"
)

// Que Linear no encuentre la issue de un enlace se apunta una sola vez, y la
// entrada viaja con el enlace cuando su issue se fusiona en otro: el
// historial del que queda tiene a la vez la fusión y la issue no encontrada.
func TestLinkMissingOnceAndAfterMerge(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	p, err := s.CreateProject(ctx, "web", randomHex(t, 16))
	if err != nil {
		t.Fatal(err)
	}
	var into, other int64
	for _, dst := range []*int64{&into, &other} {
		if err := s.pool.QueryRow(ctx, `INSERT INTO issues (project_id, fingerprint, title, first_seen, last_seen, event_count)
			VALUES ($1, $2, 'TypeError', now(), now(), 1) RETURNING id`, p.ID, randomHex(t, 8)).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	l, err := SaveLink(ctx, s.pool, IssueLink{IssueID: other, Provider: ProviderLinear, Kind: LinkIssue,
		ExternalID: "lin-1", Identifier: "ERR-1"}, false)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, false} {
		if got, err := s.MarkLinkMissing(ctx, l.ID); err != nil || got != want {
			t.Fatalf("vez %d: MarkLinkMissing = %v, %v; quiero %v", i+1, got, err, want)
		}
	}
	count := func(id int64) map[string]int {
		h, err := s.History(ctx, id, nil)
		if err != nil {
			t.Fatal(err)
		}
		n := map[string]int{}
		for _, e := range h {
			n[e.Type]++
			if e.Type == "link_missing" && (e.Author != nil || e.Link == nil || e.Link.ExternalID != "lin-1") {
				t.Errorf("entrada = %+v", e)
			}
		}
		return n
	}
	if n := count(other); n["link_missing"] != 1 {
		t.Fatalf("historial antes de fusionar = %v", n)
	}
	ana := Actor{Name: "ana", Kind: ActorUser}
	if _, err := s.MergeIssues(ctx, into, []int64{other}, MergeChange{Actor: &ana, Source: SourceUI}); err != nil {
		t.Fatal(err)
	}
	if n := count(into); n["link_missing"] != 1 || n["merge"] != 1 {
		t.Fatalf("historial tras fusionar = %v; quiero una fusión y una issue no encontrada", n)
	}
}
