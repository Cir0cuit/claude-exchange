package review

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Limits of the page server. It serves one page to one browser on this
// computer, so they are tight.
const (
	maxBody       = 1 << 20  // bytes of a submit
	maxHeader     = 16 << 10 // bytes of request headers
	headerTimeout = 5 * time.Second
	ioTimeout     = 10 * time.Second
	shutdownWait  = 3 * time.Second
)

// The answers the page can send for an item. Merge has "@<host>" after it
// where the user chose between the versions of several hosts.
const (
	answerMerge   = "merge"
	answerAdapt   = "adapt"
	answerDecline = "decline"
	answerLater   = "later"
)

func validAnswer(a string) bool {
	return a == answerMerge || a == answerAdapt || a == answerDecline || a == answerLater
}

// States of the one page a server serves.
const (
	stateOpen = iota // waiting for the user's answer
	stateSent        // one valid answer was accepted
	stateOver        // closed without an answer: deadline or interrupt
)

// server serves one review page and accepts one answer for it. Only two
// addresses exist, both behind a secret in the path:
//
//	GET  /r/<secret>/        the page
//	POST /r/<secret>/submit  the answers, once
//
// It cannot apply anything and it has no other function.
type server struct {
	secret string              // 128 random bits, hex
	nonce  string              // for the page's one script
	page   []byte              // the rendered page
	ids    map[string][]string // the items on the page, with the answers each one offers

	// host is "127.0.0.1:<port>", the only Host a request may name. It is
	// set once, before the first request is served.
	host string

	mu    sync.Mutex
	state int
	// answers receives the one accepted submit: item id → answer, for the
	// items the user answered.
	answers chan map[string]string
}

// randomHex returns n random bytes as hex.
func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("cannot get random bytes for the page address: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// newServer prepares a server for the items with these ids and the answers
// each card offers. render gets the script nonce and returns the page.
func newServer(ids map[string][]string, render func(nonce string) ([]byte, error)) (*server, error) {
	secret, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	nonce, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	page, err := render(nonce)
	if err != nil {
		return nil, err
	}
	s := &server{secret: secret, nonce: nonce, page: page, ids: map[string][]string{}, answers: make(chan map[string]string, 1)}
	for id, offered := range ids {
		s.ids[id] = offered
	}
	return s, nil
}

// pagePath is the path of the page; submitPath that of its answer.
func (s *server) pagePath() string   { return "/r/" + s.secret + "/" }
func (s *server) submitPath() string { return s.pagePath() + "submit" }

// url is the address of the page.
func (s *server) url() string { return "http://" + s.host + s.pagePath() }

// end closes the page without an answer. It reports false when an answer
// was accepted first: that answer then waits in s.answers.
func (s *server) end() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state == stateSent {
		return false
	}
	s.state = stateOver
	return true
}

// samePath compares a request path with an expected one in constant time,
// so the time a wrong guess takes says nothing about the secret.
func samePath(got, want string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func (s *server) headers(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+s.nonce+"'; style-src 'unsafe-inline'; connect-src 'self'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
}

// refuse answers with a status and one plain line.
func refuse(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	io.WriteString(w, text+"\n")
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.headers(w)
	// A page of another site that resolves its own name to 127.0.0.1 sends
	// that name as Host: only the literal address is served.
	if r.Host != s.host {
		refuse(w, http.StatusForbidden, "This address is not served.")
		return
	}
	isPage := r.Method == http.MethodGet && samePath(r.URL.Path, s.pagePath())
	isSubmit := r.Method == http.MethodPost && samePath(r.URL.Path, s.submitPath())
	switch {
	case isPage:
		s.servePage(w)
	case isSubmit:
		s.serveSubmit(w, r)
	default:
		refuse(w, http.StatusNotFound, "Not found.")
	}
}

func (s *server) servePage(w http.ResponseWriter) {
	s.mu.Lock()
	state := s.state
	s.mu.Unlock()
	if state != stateOpen {
		refuse(w, http.StatusGone, "This review page was already sent, or its time is over.")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(s.page)
}

func (s *server) serveSubmit(w http.ResponseWriter, r *http.Request) {
	// Only the page itself may send: a form or script of another site has
	// another origin, and cannot send JSON without asking first.
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+s.host {
		refuse(w, http.StatusForbidden, "Answers are accepted from the review page only.")
		return
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		refuse(w, http.StatusForbidden, "Answers are accepted from the review page only.")
		return
	}
	if kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || kind != "application/json" {
		refuse(w, http.StatusUnsupportedMediaType, "Answers must be sent as application/json.")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			refuse(w, http.StatusRequestEntityTooLarge, "The answer is too large.")
			return
		}
		refuse(w, http.StatusBadRequest, "The answer could not be read.")
		return
	}
	// Everything is checked before anything is accepted: one wrong id or
	// value refuses the whole answer.
	var answers map[string]string
	dec := json.NewDecoder(strings.NewReader(string(data)))
	if err := dec.Decode(&answers); err != nil || answers == nil || dec.More() {
		refuse(w, http.StatusBadRequest, "The answer is not a JSON object of item ids and answers.")
		return
	}
	for id, a := range answers {
		offered, known := s.ids[id]
		if !known {
			refuse(w, http.StatusBadRequest, "The answer names an item that is not on the page.")
			return
		}
		if kind, _, _ := strings.Cut(a, "@"); !validAnswer(kind) {
			refuse(w, http.StatusBadRequest, "An answer must be merge, adapt, decline or later.")
			return
		}
		// Adapt is an answer only where the page showed the adapted text, and
		// a version only where it showed that one.
		if !contains(offered, a) {
			refuse(w, http.StatusBadRequest, "An answer was not offered for one of the items.")
			return
		}
	}

	s.mu.Lock()
	if s.state != stateOpen {
		s.mu.Unlock()
		refuse(w, http.StatusGone, "This review page was already sent, or its time is over.")
		return
	}
	s.state = stateSent
	s.mu.Unlock()
	s.answers <- answers // buffered: never blocks, there is one answer

	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, `{"ok":true}`+"\n")
}

// listener is a running page server.
type listener struct {
	srv  *http.Server
	done chan error // closed when Serve returned; holds its error, if any
}

// listen starts serving s on a free port of 127.0.0.1, which nothing
// outside this computer can reach.
func listen(s *server) (*listener, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("cannot open a local port for the review page: %w", err)
	}
	s.host = ln.Addr().String()
	l := &listener{
		srv: &http.Server{
			Handler:           s,
			ReadHeaderTimeout: headerTimeout,
			ReadTimeout:       ioTimeout,
			WriteTimeout:      ioTimeout,
			MaxHeaderBytes:    maxHeader,
			ErrorLog:          log.New(io.Discard, "", 0),
		},
		done: make(chan error, 1),
	}
	// One page, one answer: no connection is kept open for a next request,
	// so nothing is left to wait for when the server stops.
	l.srv.SetKeepAlivesEnabled(false)
	go func() {
		err := l.srv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		l.done <- err
		close(l.done)
	}()
	return l, nil
}
