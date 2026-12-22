package profiles

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

var shaRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// ResolveHead returns the commit of a git repository's default branch, as
// `git ls-remote <repo> HEAD` does: git's smart-HTTP ref advertisement lists
// HEAD first, so only its start is read. Any git host works, no API key.
func ResolveHead(ctx context.Context, client *http.Client, repo string) (string, error) {
	u := strings.TrimSuffix(repo, "/")
	if !strings.HasSuffix(u, ".git") {
		u += ".git"
	}
	u += "/info/refs?service=git-upload-pack"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "ratatosk")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("trash: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("trash: GET %s: %s", u, resp.Status)
	}
	r := bufio.NewReader(io.LimitReader(resp.Body, 1<<20))
	for range 4 { // "# service=…", a flush, then the first ref
		var size [4]byte
		if _, err := io.ReadFull(r, size[:]); err != nil {
			return "", fmt.Errorf("trash: %s: %w", u, err)
		}
		n, err := strconv.ParseUint(string(size[:]), 16, 16)
		if err != nil {
			return "", fmt.Errorf("trash: %s: not a git ref listing", u)
		}
		if n == 0 { // flush
			continue
		}
		if n < 4 {
			return "", fmt.Errorf("trash: %s: bad git packet", u)
		}
		line := make([]byte, n-4)
		if _, err := io.ReadFull(r, line); err != nil {
			return "", err
		}
		s := strings.TrimRight(string(line), "\n")
		if strings.HasPrefix(s, "# ") {
			continue
		}
		ref, rest, _ := strings.Cut(s, " ")
		name, _, _ := strings.Cut(rest, "\x00")
		if name == "HEAD" && shaRe.MatchString(ref) {
			return ref, nil
		}
		break
	}
	return "", errors.New("trash: " + u + " lists no HEAD")
}
