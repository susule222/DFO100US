package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"dfolan/internal/events"
	"dfolan/internal/storage"
)

const lotusRankTop = "/rank/luckyGame"
const lotusRankSearch = lotusRankTop + "/search"

// The native ranking popup 0x635 is an HTTP/JSON client, not a 681
// subcommand. Its eventrankingsystem.etc entry provides the paths/columns;
// 0x1405BFC70 consumes the response as a bare array and 0x1405C16D0
// resolves the configured field names and number/string value types.
func lotusRankHandler(host string, store *storage.Store, source, eventsPath string, now func() time.Time) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		remote, _, splitErr := net.SplitHostPort(r.RemoteAddr)
		ip := net.ParseIP(remote)
		if splitErr != nil || ip == nil || !ip.IsLoopback() || r.Host != host {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", 405)
			return
		}
		if len(r.URL.RawQuery) > 256 {
			http.Error(w, "invalid query", 400)
			return
		}
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			http.Error(w, "invalid query", 400)
			return
		}
		var name string
		switch r.URL.Path {
		case lotusRankTop:
			if len(q) != 0 {
				http.Error(w, "invalid query", 400)
				return
			}
		case lotusRankSearch:
			names := q["adventureName"]
			if len(q) != 1 || len(names) != 1 || names[0] == "" || len(names[0]) > 64 ||
				!utf8.ValidString(names[0]) || strings.ContainsFunc(names[0], unicode.IsControl) {
				http.Error(w, "invalid adventure name", 400)
				return
			}
			name = names[0]
		default:
			http.NotFound(w, r)
			return
		}
		start, _, active := events.LoadBestEffort(eventsPath).Lotus.ActiveWindow(now())
		if !active {
			http.NotFound(w, r)
			return
		}
		rows, err := store.LotusPublicRanking(r.Context(), source, events.SummerSeasonKey(start), name)
		if err != nil {
			http.Error(w, "ranking unavailable", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rows)
	})
}

func loadLotusRankReceipt(path, bind string) error {
	host, port, err := net.SplitHostPort(bind)
	p, e := strconv.Atoi(port)
	if err != nil || e != nil || host != "127.0.0.1" || p < 1024 || p > 65535 || strconv.Itoa(p) != port {
		return fmt.Errorf("Lotus rank candidate uses an explicit IPv4 loopback port")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var rec struct {
		SHA  string `json:"candidate_sha256"`
		Rank struct {
			Top    string `json:"top"`
			Search string `json:"search"`
			Path   string `json:"path"`
		} `json:"lotus_rank_loopback"`
	}
	if err := json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&rec); err != nil {
		return err
	}
	url := "http://" + bind + lotusRankTop
	if rec.Rank.Top != url || rec.Rank.Search != "http://"+bind+lotusRankSearch+"?adventureName=%s" ||
		rec.Rank.Path != "etc/eventrankingsystem.etc" {
		return fmt.Errorf("Lotus rank candidate lacks matching loopback URL proof")
	}
	pvf, err := os.Open(filepath.Join(filepath.Dir(path), "Script.pvf"))
	if err != nil {
		return err
	}
	defer pvf.Close()
	h := sha256.New()
	if _, err = io.Copy(h, pvf); err != nil {
		return err
	}
	if rec.SHA != hex.EncodeToString(h.Sum(nil)) {
		return fmt.Errorf("Lotus rank candidate PVF digest mismatch")
	}
	return nil
}

func startLotusRankCandidate(bind, receipt, source, eventsPath string, store *storage.Store) (*http.Server, net.Listener, error) {
	if store == nil || len(source) != 64 || eventsPath == "" {
		return nil, nil, fmt.Errorf("Lotus rank candidate needs a source-matched store and event policy")
	}
	if err := loadLotusRankReceipt(receipt, bind); err != nil {
		return nil, nil, err
	}
	ln, err := net.Listen("tcp4", bind)
	if err != nil {
		return nil, nil, err
	}
	srv := &http.Server{Handler: lotusRankHandler(bind, store, source, eventsPath, time.Now),
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 4 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 4096}
	return srv, ln, nil
}
