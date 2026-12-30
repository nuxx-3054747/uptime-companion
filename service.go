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

const (
	// serviceRequestTimeout is how long the alert service has to answer one request.
	serviceRequestTimeout = 15 * time.Second

	// maxServiceResponseBytes is the most that is read of one answer from the service: 64 KiB.
	maxServiceResponseBytes = 64 * 1024
)

// The message types below match packages/protocol; companion_test.go checks them against its
// examples.

// PairStartRequest asks the service for a pairing code.
type PairStartRequest struct {
	ComputerName string `json:"computerName"`
	Platform     string `json:"platform"`
	AppVersion   string `json:"appVersion"`
}

// PairStartResponse holds the code to show to the player, and what is needed to find out when
// they have entered it.
type PairStartResponse struct {
	// Code is what the player types in on the website.
	Code string `json:"code"`
	// PollToken identifies this pairing when asking about it. The player never sees it.
	PollToken string `json:"pollToken"`
	// VerifyURL is the page where the player enters the code.
	VerifyURL string `json:"verifyUrl"`
	// ExpiresInS is how long the code works, in seconds.
	ExpiresInS int `json:"expiresInS"`
	// PollIntervalS is how long to wait between questions, in seconds.
	PollIntervalS int `json:"pollIntervalS"`
}

// PairPollRequest asks whether the player has entered the code yet.
type PairPollRequest struct {
	PollToken string `json:"pollToken"`
}

// PairPollResponse says how far a pairing has got.
type PairPollResponse struct {
	Status string `json:"status"`
	// Token is this computer's secret for sending heartbeats. It comes only once paired.
	Token string `json:"token,omitempty"`
}

// Heartbeat is one report about the game.
type Heartbeat struct {
	// Run identifies this run of the companion.
	Run string `json:"run"`
	// Seq rises with each heartbeat in a run, so the service can ignore one that arrives late.
	Seq         int    `json:"seq"`
	AppVersion  string `json:"appVersion"`
	GameVersion string `json:"gameVersion,omitempty"`
	// State is one of the state constants in game.go.
	State     string     `json:"state"`
	World     *World     `json:"world,omitempty"`
	Incidents *Incidents `json:"incidents,omitempty"`
	// Closing is true when the player is closing the companion on purpose.
	Closing bool `json:"closing"`
}

// HeartbeatResponse says when the service wants to hear from the companion again.
type HeartbeatResponse struct {
	// NextInS is the time until the next heartbeat, in seconds.
	NextInS int `json:"nextInS"`
}

// errUnpaired means the service no longer knows this computer's token.
var errUnpaired = errors.New("this computer is no longer paired")

// serviceError is a refusal with a reason worth showing.
type serviceError struct {
	status  int // the HTTP status code
	message string
}

func (e *serviceError) Error() string { return e.message }

// Service sends messages to the alert service.
type Service struct {
	base string // the address of the service, without a slash at the end
	http *http.Client
}

// newService accepts only HTTPS, except on this computer, so a token is never sent in the clear.
func newService(address string) (*Service, error) {
	parsedAddress, err := url.Parse(address)
	if err != nil || parsedAddress.Host == "" {
		return nil, fmt.Errorf("%q is not a web address", address)
	}

	hostname := parsedAddress.Hostname()
	isThisComputer := hostname == "localhost" || net.ParseIP(hostname).IsLoopback()
	isSecure := parsedAddress.Scheme == "https"
	isLocalHTTP := parsedAddress.Scheme == "http" && isThisComputer
	if !isSecure && !isLocalHTTP {
		return nil, fmt.Errorf("the service address must start with https://")
	}

	// Rebuilt from its parts, which leaves out any user name, query or fragment.
	base := parsedAddress.Scheme + "://" + parsedAddress.Host + parsedAddress.Path
	return &Service{
		base: strings.TrimRight(base, "/"),
		http: &http.Client{
			Timeout: serviceRequestTimeout,
			// Following a redirect could carry the token somewhere else.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// post sends message as JSON and decodes the answer into the value that destination points to.
// token may be empty, for the requests made before this computer is paired.
//
// The errors it returns are shown to the player, so they are written for them.
func (s *Service) post(ctx context.Context, path, token string, message, destination any) error {
	requestBody, err := json.Marshal(message)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+path, bytes.NewReader(requestBody))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", appName+"/"+version)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}

	response, err := s.http.Do(request)
	if err != nil {
		return errors.New("can't reach the alert service")
	}
	defer response.Body.Close()

	responseBody, err := io.ReadAll(io.LimitReader(response.Body, maxServiceResponseBytes))
	if err != nil {
		return errors.New("the alert service stopped answering")
	}

	if response.StatusCode != http.StatusOK {
		return refusalError(response.StatusCode, responseBody)
	}
	return json.Unmarshal(responseBody, destination)
}

// refusalError turns an answer other than 200 into the error that describes it.
func refusalError(status int, responseBody []byte) error {
	var refusal struct {
		Error string `json:"error"`
	}
	// The body may not be JSON, for example when a proxy answered. The reason then stays empty.
	_ = json.Unmarshal(responseBody, &refusal)

	// Only the service itself says "Not paired". A 401 from anything in between must not
	// make the app throw its token away.
	if status == http.StatusUnauthorized && refusal.Error == "Not paired" {
		return errUnpaired
	}

	if refusal.Error == "" {
		refusal.Error = fmt.Sprintf("the alert service answered %d", status)
	}
	return &serviceError{status: status, message: refusal.Error}
}

// StartPairing asks for a new pairing code.
func (s *Service) StartPairing(ctx context.Context, request PairStartRequest) (PairStartResponse, error) {
	var response PairStartResponse
	err := s.post(ctx, "/v1/pair/start", "", request, &response)
	return response, err
}

// PollPairing asks whether the player has entered the code. pollToken comes from StartPairing.
func (s *Service) PollPairing(ctx context.Context, pollToken string) (PairPollResponse, error) {
	var response PairPollResponse
	err := s.post(ctx, "/v1/pair/poll", "", PairPollRequest{PollToken: pollToken}, &response)
	return response, err
}

// Send reports on the game. It returns errUnpaired when the service no longer knows the token.
func (s *Service) Send(ctx context.Context, token string, heartbeat Heartbeat) (HeartbeatResponse, error) {
	var response HeartbeatResponse
	err := s.post(ctx, "/v1/heartbeat", token, heartbeat, &response)
	return response, err
}
