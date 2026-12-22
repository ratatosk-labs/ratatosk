// Package download talks to usenet download clients (SABnzbd, NZBGet) and
// fetches NZBs from indexers, as Sonarr's UsenetClientBase does.
package download

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"ratatosk/internal/config"
)

// Status is a client item's state (Sonarr DownloadItemStatus).
type Status string

const (
	Queued      Status = "queued"
	Paused      Status = "paused"
	Downloading Status = "downloading"
	Completed   Status = "completed"
	Failed      Status = "failed"
	Warning     Status = "warning"
)

// Item is one download in a client's queue or history.
type Item struct {
	ID         string
	Title      string
	Category   string
	Status     Status
	Size       int64
	Remaining  int64
	OutputPath string // as the client sees it; history items only
	Message    string
	ETA        time.Duration // time left to download; 0 when unknown (queue items)
	Speed      int64         // the client's download rate in bytes/s (queue items)
}

// Client is a download client.
type Client interface {
	// Add uploads an NZB and returns the client's id for it.
	Add(ctx context.Context, nzb []byte, filename, category string) (string, error)
	// Items lists queue and history.
	Items(ctx context.Context) ([]Item, error)
	// Remove deletes an item from the queue or history, with its files when deleteData.
	Remove(ctx context.Context, id string, deleteData bool) error
}

// ErrUnavailable marks a release the indexer no longer serves.
var ErrUnavailable = errors.New("release no longer available")

// FetchNZB downloads and validates an NZB (Sonarr NzbValidationService).
func FetchNZB(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, redact(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, ErrUnavailable
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("indexer returned %s", resp.Status)
	}
	if err := validateNZB(body); err != nil {
		return nil, fmt.Errorf("invalid NZB: %w", err)
	}
	return body, nil
}

func validateNZB(data []byte) error {
	var doc struct {
		XMLName xml.Name
		Files   []struct{} `xml:"file"`
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	if err := dec.Decode(&doc); err != nil {
		return err
	}
	if doc.XMLName.Local != "nzb" {
		return fmt.Errorf("root element is <%s>, not <nzb>", doc.XMLName.Local)
	}
	if len(doc.Files) == 0 {
		return errors.New("no files")
	}
	return nil
}

func readJSON(resp *http.Response, what string) ([]byte, error) {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("%s: authentication failed (%s)", what, resp.Status)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", what, resp.Status)
	}
	return body, nil
}

// New builds the client for a configured download client.
func New(c config.Client, s config.ClientSecret, hc *http.Client) Client {
	if (c.Type == "nzbget" && s.Username == "") || (c.Type != "nzbget" && s.APIKey == "") {
		return notSetUp(c.Name)
	}
	if c.Type == "nzbget" {
		return &NZBGet{URL: c.URL, Username: s.Username, Password: s.Password, HTTP: hc}
	}
	return &SABnzbd{URL: c.URL, APIKey: s.APIKey, HTTP: hc}
}

// notSetUp is a client without its secret (SPEC §5: set on the Status page).
type notSetUp string

func (n notSetUp) err() error {
	return fmt.Errorf("%s is not set up: its secret is missing (Status page)", string(n))
}
func (n notSetUp) Add(context.Context, []byte, string, string) (string, error) { return "", n.err() }
func (n notSetUp) Items(context.Context) ([]Item, error)                       { return nil, n.err() }
func (n notSetUp) Remove(context.Context, string, bool) error                  { return n.err() }

// redact drops the query (API keys) from the URL in a transport error.
func redact(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if u, perr := url.Parse(ue.URL); perr == nil {
			u.RawQuery = ""
			ue.URL = u.String()
		}
	}
	return err
}
