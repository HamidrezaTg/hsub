package server

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"os"
	"time"

	"hsub/internal/asn"
	"hsub/internal/reports"
	"hsub/internal/users"
)

const (
	maxReportBody     = 64 << 10
	maxReportUnpacked = 256 << 10
	reportEvery       = 10 * time.Minute
	asnPerDay         = 30
	asnRecheck        = time.Minute
)

// reserveReport takes the user's report slot (one accepted report per reportEvery). It returns a function that
// gives the slot back when the report turns out unusable.
func (s *Server) reserveReport(user string) (release func(), ok bool) {
	now := s.now()
	s.rmu.Lock()
	defer s.rmu.Unlock()
	prev, had := s.lastRep[user]
	if had && now.Sub(prev) < reportEvery {
		return nil, false
	}
	if len(s.lastRep) > 10000 {
		for k, t := range s.lastRep {
			if now.Sub(t) >= reportEvery {
				delete(s.lastRep, k)
			}
		}
	}
	s.lastRep[user] = now
	return func() {
		s.rmu.Lock()
		defer s.rmu.Unlock()
		if had {
			s.lastRep[user] = prev
		} else {
			delete(s.lastRep, user)
		}
	}, true
}

// readReportBody returns the (decompressed) body, or an error for anything out of bounds.
func readReportBody(r *http.Request) ([]byte, error) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return nil, errors.New("content type")
	}
	if r.ContentLength > maxReportBody {
		return nil, errors.New("too large")
	}
	raw, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, maxReportBody))
	if err != nil {
		return nil, err
	}
	switch r.Header.Get("Content-Encoding") {
	case "", "identity":
		return raw, nil
	case "gzip":
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		out, err := io.ReadAll(io.LimitReader(zr, maxReportUnpacked+1))
		if err != nil {
			return nil, err
		}
		if len(out) > maxReportUnpacked {
			return nil, errors.New("too large when unpacked")
		}
		return out, nil
	}
	return nil, errors.New("content encoding")
}

// handleReport stores one diagnostics report. Everything unusable gets the decoy; an accepted or rate-limited
// report gets 204 so clients do not retry. The body is never logged.
func (s *Server) handleReport(w http.ResponseWriter, r *http.Request, u *users.User, ip string) {
	release, ok := s.reserveReport(u.Name)
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	body, err := readReportBody(r)
	if err == nil {
		err = reports.Validate(body)
	}
	if err != nil {
		release()
		s.log.Info("report refused", "user", u.Name, "why", err.Error())
		s.decoyPage(w)
		return
	}
	h, err := s.store.IPHash(ip)
	var line []byte
	if err == nil {
		line, err = reports.Annotate(body, s.now().Unix(), u.Name, h)
	}
	if err == nil {
		err = s.store.Append(line)
	}
	if err != nil {
		release()
		s.log.Error("report not stored", "user", u.Name, "err", err)
	} else {
		s.log.Info("report stored", "user", u.Name, "bytes", len(body))
	}
	w.WriteHeader(http.StatusNoContent)
}

// asnDatabase returns the IP-to-ASN table, reloading it when its file changed (checked at most once a minute).
func (s *Server) asnDatabase() *asn.DB {
	now := s.now()
	if !s.asnCheck.IsZero() && now.Sub(s.asnCheck) < asnRecheck {
		return s.asnDB
	}
	s.asnCheck = now
	p := s.cfg.ASNPath()
	st := users.StatStamp(p)
	if s.asnSeen && st == s.asnStamp {
		return s.asnDB
	}
	s.asnSeen, s.asnStamp = true, st
	if _, err := os.Stat(p); err != nil {
		s.asnDB = nil // missing: the endpoint answers asn 0
		return nil
	}
	db, err := asn.Load(p)
	if err != nil {
		s.log.Error("asn table not loaded, keeping the previous one", "err", err)
		return s.asnDB
	}
	s.asnDB = db
	s.log.Info("asn table loaded", "ranges", db.Len())
	return db
}

// handleASN answers with the requester's AS number. The address is only used for the lookup: it is not logged or stored.
func (s *Server) handleASN(w http.ResponseWriter, u *users.User, ip string) {
	day := s.now().UTC().Format("2006-01-02")
	s.amu.Lock()
	if s.asnDay != day {
		s.asnDay, s.asnCount = day, map[string]int{}
	}
	s.asnCount[u.Name]++
	over := s.asnCount[u.Name] > asnPerDay
	var info asn.Info
	if !over {
		if a, err := netip.ParseAddr(ip); err == nil {
			info, _ = s.asnDatabase().Lookup(a)
		} else {
			s.asnDatabase()
		}
	}
	s.amu.Unlock()
	if over {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var out any = map[string]any{"asn": 0}
	if info.ASN != 0 {
		out = struct {
			ASN uint32 `json:"asn"`
			Org string `json:"org"`
			CC  string `json:"cc"`
		}{info.ASN, info.Org, info.CC}
	}
	b, _ := json.Marshal(out)
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(b)
}
