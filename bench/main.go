// Bench harness for Pulse resume numbers.
// Usage:
//
//	go run ./bench -cmd seed -followers 5200 -targets 1
//	go run ./bench -cmd follow-load -n 5000 -c 50
//	go run ./bench -cmd delivery -n 1000
//	go run ./bench -cmd outbox-load -n 1000 -c 50
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const baseURL = "http://127.0.0.1:8080"

type loginResp struct {
	Token string `json:"token"`
	Name  string `json:"name"`
}

type registerResp struct {
	ID int64 `json:"id"`
}

func main() {
	cmd := flag.String("cmd", "", "seed | follow-load | delivery | outbox-load | reset-follows")
	n := flag.Int("n", 5000, "request / sample count")
	c := flag.Int("c", 50, "concurrency")
	followers := flag.Int("followers", 5200, "users who will follow")
	targets := flag.Int("targets", 1, "users who receive follows")
	outDir := flag.String("out", "benchout", "directory for tokens/ids")
	flag.Parse()

	switch *cmd {
	case "seed":
		if err := seed(*outDir, *followers, *targets); err != nil {
			fatal(err)
		}
	case "follow-load":
		if err := followLoad(*outDir, *n, *c); err != nil {
			fatal(err)
		}
	case "delivery":
		if err := deliveryLatency(*outDir, *n); err != nil {
			fatal(err)
		}
	case "outbox-load":
		if err := followLoad(*outDir, *n, *c); err != nil {
			fatal(err)
		}
	case "reset-follows":
		if err := resetFollows(*outDir); err != nil {
			fatal(err)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown -cmd %q\n", *cmd)
		os.Exit(2)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}

func seed(outDir string, followers, targets int) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}

	type user struct {
		ID    int64  `json:"id"`
		Email string `json:"email"`
		Token string `json:"token"`
	}

	targetUsers := make([]user, 0, targets)
	for i := 0; i < targets; i++ {
		email := fmt.Sprintf("target%d@bench.pulse", i)
		pass := "bench-pass-1"
		name := fmt.Sprintf("target%d", i)
		id, err := register(email, pass, name)
		if err != nil {
			return fmt.Errorf("register target %d: %w", i, err)
		}
		tok, err := login(email, pass)
		if err != nil {
			return fmt.Errorf("login target %d: %w", i, err)
		}
		targetUsers = append(targetUsers, user{ID: id, Email: email, Token: tok})
		fmt.Printf("target %d id=%d\n", i, id)
	}

	followerUsers := make([]user, 0, followers)
	for i := 0; i < followers; i++ {
		email := fmt.Sprintf("follower%d@bench.pulse", i)
		pass := "bench-pass-1"
		name := fmt.Sprintf("follower%d", i)
		id, err := register(email, pass, name)
		if err != nil {
			return fmt.Errorf("register follower %d: %w", i, err)
		}
		tok, err := login(email, pass)
		if err != nil {
			return fmt.Errorf("login follower %d: %w", i, err)
		}
		followerUsers = append(followerUsers, user{ID: id, Email: email, Token: tok})
		if (i+1)%500 == 0 {
			fmt.Printf("registered followers %d/%d\n", i+1, followers)
		}
	}

	tb, _ := json.MarshalIndent(targetUsers, "", "  ")
	fb, _ := json.MarshalIndent(followerUsers, "", "  ")
	if err := os.WriteFile(filepath.Join(outDir, "targets.json"), tb, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(outDir, "followers.json"), fb, 0o644); err != nil {
		return err
	}
	fmt.Printf("seeded %d targets, %d followers -> %s\n", targets, followers, outDir)
	return nil
}

type storedUser struct {
	ID    int64  `json:"id"`
	Email string `json:"email"`
	Token string `json:"token"`
}

func loadUsers(path string) ([]storedUser, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var users []storedUser
	if err := json.Unmarshal(b, &users); err != nil {
		return nil, err
	}
	return users, nil
}

func followLoad(outDir string, n, concurrency int) error {
	targets, err := loadUsers(filepath.Join(outDir, "targets.json"))
	if err != nil {
		return err
	}
	followers, err := loadUsers(filepath.Join(outDir, "followers.json"))
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return fmt.Errorf("no targets")
	}
	if n > len(followers) {
		return fmt.Errorf("need %d followers, have %d — re-seed", n, len(followers))
	}

	targetID := targets[0].ID
	type job struct {
		token string
	}
	jobs := make(chan job, n)
	for i := 0; i < n; i++ {
		jobs <- job{token: followers[i].Token}
	}
	close(jobs)

	var (
		okCount   atomic.Int64
		failCount atomic.Int64
		latMu     sync.Mutex
		lats      []time.Duration
	)

	client := &http.Client{Timeout: 30 * time.Second}
	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				url := fmt.Sprintf("%s/users/%d/follow", baseURL, targetID)
				req, _ := http.NewRequest(http.MethodPost, url, nil)
				req.Header.Set("Authorization", "Bearer "+j.token)
				t0 := time.Now()
				resp, err := client.Do(req)
				d := time.Since(t0)
				if err != nil {
					failCount.Add(1)
					continue
				}
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				latMu.Lock()
				lats = append(lats, d)
				latMu.Unlock()
				if resp.StatusCode == http.StatusCreated {
					okCount.Add(1)
				} else {
					failCount.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)

	sort.Slice(lats, func(i, j int) bool { return lats[i] < lats[j] })
	p95 := percentile(lats, 95)
	rps := float64(n) / elapsed.Seconds()
	fmt.Printf("follow-load n=%d c=%d ok=%d fail=%d elapsed=%s rps=%.2f p95=%s\n",
		n, concurrency, okCount.Load(), failCount.Load(), elapsed.Round(time.Millisecond), rps, p95)
	return nil
}

func resetFollows(outDir string) error {
	// Best-effort unfollow all seeded followers from target 0 via API.
	targets, err := loadUsers(filepath.Join(outDir, "targets.json"))
	if err != nil {
		return err
	}
	followers, err := loadUsers(filepath.Join(outDir, "followers.json"))
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return fmt.Errorf("no targets")
	}
	targetID := targets[0].ID
	client := &http.Client{Timeout: 15 * time.Second}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 50)
	for _, f := range followers {
		wg.Add(1)
		sem <- struct{}{}
		go func(tok string) {
			defer wg.Done()
			defer func() { <-sem }()
			req, _ := http.NewRequest(http.MethodDelete, fmt.Sprintf("%s/users/%d/follow", baseURL, targetID), nil)
			req.Header.Set("Authorization", "Bearer "+tok)
			resp, err := client.Do(req)
			if err == nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}(f.Token)
	}
	wg.Wait()
	fmt.Println("reset-follows done")
	return nil
}

func deliveryLatency(outDir string, n int) error {
	targets, err := loadUsers(filepath.Join(outDir, "targets.json"))
	if err != nil {
		return err
	}
	followers, err := loadUsers(filepath.Join(outDir, "followers.json"))
	if err != nil {
		return err
	}
	if len(targets) == 0 || len(followers) < n {
		return fmt.Errorf("need target + %d followers", n)
	}

	target := targets[0]
	wsURL := "ws://127.0.0.1:8080/ws"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+target.Token)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		return fmt.Errorf("ws dial: %w", err)
	}
	defer conn.Close()

	type arrival struct{}
	arrivals := make(chan arrival, 8)
	errCh := make(chan error, 1)
	go func() {
		for {
			_, _, err := conn.ReadMessage()
			if err != nil {
				errCh <- err
				return
			}
			select {
			case arrivals <- arrival{}:
			default:
			}
		}
	}()

	// Drain any leftover messages.
	time.Sleep(200 * time.Millisecond)
	for {
		select {
		case <-arrivals:
		default:
			goto start
		}
	}

start:
	client := &http.Client{Timeout: 30 * time.Second}
	lats := make([]time.Duration, 0, n)
	for i := 0; i < n; i++ {
		tok := followers[i].Token
		req, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/users/%d/follow", baseURL, target.ID), nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		t0 := time.Now()
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("follow %d: %w", i, err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			return fmt.Errorf("follow %d: status %d", i, resp.StatusCode)
		}

		deadline := time.After(30 * time.Second)
		select {
		case <-arrivals:
			lats = append(lats, time.Since(t0))
		case err := <-errCh:
			return fmt.Errorf("ws read: %w", err)
		case <-deadline:
			return fmt.Errorf("timeout waiting for notification %d", i)
		}
		if (i+1)%100 == 0 {
			fmt.Printf("delivery %d/%d last=%s\n", i+1, n, lats[len(lats)-1])
		}
	}

	sort.Slice(lats, func(i, j int) bool { return lats[i] < lats[j] })
	fmt.Printf("delivery n=%d p50=%s p95=%s min=%s max=%s\n",
		n, percentile(lats, 50), percentile(lats, 95), lats[0], lats[len(lats)-1])
	return nil
}

func percentile(sorted []time.Duration, p int) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := (p * len(sorted)) / 100
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	if idx < 0 {
		idx = 0
	}
	return sorted[idx]
}

func register(email, password, userName string) (int64, error) {
	body, _ := json.Marshal(map[string]string{
		"email":    email,
		"password": password,
		"userName": userName,
	})
	resp, err := http.Post(baseURL+"/register", "application/json", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		return 0, fmt.Errorf("register %s: %s %s", email, resp.Status, b)
	}
	var out registerResp
	if err := json.Unmarshal(b, &out); err != nil {
		return 0, err
	}
	return out.ID, nil
}

func login(email, password string) (string, error) {
	body, _ := json.Marshal(map[string]string{
		"email":    email,
		"password": password,
	})
	resp, err := http.Post(baseURL+"/login", "application/json", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("login %s: %s %s", email, resp.Status, b)
	}
	var out loginResp
	if err := json.Unmarshal(b, &out); err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", fmt.Errorf("empty token")
	}
	return out.Token, nil
}
