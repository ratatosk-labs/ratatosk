package scheduler

import (
	"context"
	"errors"
	"testing"

	"ratatosk/internal/config"
	"ratatosk/internal/decide"
	"ratatosk/internal/indexer"
	"ratatosk/internal/library"
)

// Without indexers and clients the RSS job does nothing and a grab is
// refused, rather than failing every run or panicking.
func TestLibraryOnlyJobs(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{}
	rss := &RSS{Indexer: &indexer.Client{List: func() []indexer.Indexer { return indexer.Configured(cfg) }}}
	if err := rss.Run(ctx); err != nil {
		t.Errorf("rss without indexers: %v", err)
	}
	g := &Grabber{Config: func() *config.Config { return cfg }}
	if err := g.GrabAs(ctx, &decide.Decision{}, library.System); !errors.Is(err, errNoClient) {
		t.Errorf("grab without a client: %v, want %v", err, errNoClient)
	}
}
