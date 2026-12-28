package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The message types match packages/protocol; protocol_test.go checks them against its examples.

type PairStartRequest struct {
	ComputerName string `json:"computerName"`
	Platform     string `json:"platform"`
	AppVersion   string `json:"appVersion"`
}

type PairStartResponse struct {
	Code          string `json:"code"`
	PollToken     string `json:"pollToken"`
	VerifyURL     string `json:"verifyUrl"`
	ExpiresInS    int    `json:"expiresInS"`
	PollIntervalS int    `json:"pollIntervalS"`
}

type PairPollRequest struct {
	PollToken string `json:"pollToken"`
}

type PairPollResponse struct {
	Status string `json:"status"`
	Token  string `json:"token,omitempty"`
}

type Heartbeat struct {
	Run         string     `json:"run"`
	Seq         int        `json:"seq"`
	AppVersion  string     `json:"appVersion"`
	GameVersion string     `json:"gameVersion,omitempty"`
	State       string     `json:"state"`
	World       *World     `json:"world,omitempty"`
	Incidents   *Incidents `json:"incidents,omitempty"`
	Closing     bool       `json:"closing"`
}

type HeartbeatResponse struct {
	NextInS int `json:"nextInS"`
}

// errUnpaired means the service no longer knows this computer's token.
var errUnpaired = errors.New("this computer is no longer paired")

// serviceError is a refusal with a reason worth showing.
type serviceError struct {
	status  int
	message string
}

func (e *serviceError) Error() string { return e.message }

type Service struct {
	base string
	http *http.Client
}

// newService accepts only HTTPS, except on this computer, so a token is never sent in the clear.
func newService(address string) (*Service, error) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("%q is not a web address", address)
	}
	host := u.Hostname()
	local := host == "localhost" || net.ParseIP(host).IsLoopback()
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return nil, fmt.Errorf("the service address must start with https://")
	}
	return &Service{
		base: strings.TrimRight(u.Scheme+"://"+u.Host+u.Path, "/"),
		http: &http.Client{
			Timeout: 15 * time.Second,
			// Following a redirect could carry the token somewhere else.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func (s *Service) post(ctx context.Context, path, token string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", appName+"/"+version)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := s.http.Do(req)
	if err != nil {
		return errors.New("can't reach the alert service")
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return errors.New("the alert service stopped answering")
	}
	// Only the service itself says "Not paired". A 401 from anything in between must not
	// make the app throw its token away.
	var refusal struct {
		Error string `json:"error"`
	}
	if res.StatusCode != http.StatusOK {
		_ = json.Unmarshal(answer, &refusal)
		if res.StatusCode == http.StatusUnauthorized && refusal.Error == "Not paired" {
			return errUnpaired
		}
		if refusal.Error == "" {
			refusal.Error = fmt.Sprintf("the alert service answered %d", res.StatusCode)
		}
		return &serviceError{res.StatusCode, refusal.Error}
	}
	return json.Unmarshal(answer, out)
}

func (s *Service) StartPairing(ctx context.Context, in PairStartRequest) (PairStartResponse, error) {
	var out PairStartResponse
	err := s.post(ctx, "/v1/pair/start", "", in, &out)
	return out, err
}

func (s *Service) PollPairing(ctx context.Context, pollToken string) (PairPollResponse, error) {
	var out PairPollResponse
	err := s.post(ctx, "/v1/pair/poll", "", PairPollRequest{pollToken}, &out)
	return out, err
}

func (s *Service) Send(ctx context.Context, token string, beat Heartbeat) (HeartbeatResponse, error) {
	var out HeartbeatResponse
	err := s.post(ctx, "/v1/heartbeat", token, beat, &out)
	return out, err
}
