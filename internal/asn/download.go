package asn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// DefaultURL is the iptoasn.com combined table (public domain, PDDL 1.0).
const DefaultURL = "https://iptoasn.com/data/ip2asn-combined.tsv.gz"

// MaxDownload caps the downloaded file.
const MaxDownload = 50 << 20

// Download fetches the table to dest. The file is checked (it must parse) before it replaces the old one
// atomically, so a failed or truncated download never damages a working table. The result has mode 0600.
func Download(ctx context.Context, url, dest string) (ranges int, err error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "hsub")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("download: %s", resp.Status)
	}
	if resp.ContentLength > MaxDownload {
		return 0, errors.New("download: file is larger than the 50 MB cap")
	}
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(dir, ".asn-*.tmp")
	if err != nil {
		return 0, err
	}
	defer os.Remove(tmp.Name())
	n, err := io.Copy(tmp, io.LimitReader(resp.Body, MaxDownload+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, err
	}
	if n > MaxDownload {
		return 0, errors.New("download: file is larger than the 50 MB cap")
	}
	db, err := Load(tmp.Name())
	if err != nil {
		return 0, fmt.Errorf("download is not a usable table: %w", err)
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return 0, err
	}
	if err := os.Rename(tmp.Name(), dest); err != nil {
		return 0, err
	}
	return db.Len(), nil
}
