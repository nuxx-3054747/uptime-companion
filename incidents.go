package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	// maxIncidents is the most incidents in one heartbeat. It matches MAX_INCIDENTS in
	// packages/protocol.
	maxIncidents = 200

	// maxIncidentMessageLength is the most characters kept of an incident's message.
	maxIncidentMessageLength = 300
)

// Incident is an open incident as it is sent. It matches Incident in packages/protocol.
type Incident struct {
	// ID is the game's own number for the incident. It is unique only within one save.
	ID int64 `json:"id"`
	// Kind is the type of the root cause, such as "HostFailed".
	Kind string `json:"kind"`
	// Band is the severity, such as "annoying" or "serious".
	Band string `json:"band"`
	// StartedS is the game time at which the incident started, in seconds.
	StartedS int64 `json:"startedS"`
	// Message is the game's description of what went wrong.
	Message string `json:"message"`
	// Customers is how many customers are affected.
	Customers int `json:"customers"`
	// RevenuePerHour is the revenue at risk, in dollars per hour.
	RevenuePerHour float64 `json:"revenuePerHour"`
}

// Incidents is every open incident. Complete is false when there were too many to send.
type Incidents struct {
	Complete bool       `json:"complete"`
	Open     []Incident `json:"open"`
}

// gameIncident is one incident as the game's API describes it.
type gameIncident struct {
	ID                  int64   `json:"id"`
	RootKind            string  `json:"root_kind"`
	Band                string  `json:"band"`
	StartedAtNs         int64   `json:"started_at_ns"`
	ResolvedAtNs        int64   `json:"resolved_at_ns"` // 0 while the incident is open
	RootMessage         string  `json:"root_message"`
	SymptomMessage      string  `json:"symptom_message"`
	AffectedCustomerIDs []int64 `json:"affected_customer_ids"`
	RevenueAtRisk       float64 `json:"revenue_at_risk_per_hour_dollars"`
}

// Incidents asks the game which incidents are open now.
func (g *Game) Incidents(ctx context.Context) (*Incidents, error) {
	var page struct {
		Total int            `json:"total"`
		Items []gameIncident `json:"items"`
	}
	path := fmt.Sprintf("/api/v1/incidents?limit=%d", maxIncidents)
	if err := g.getJSON(ctx, path, &page); err != nil {
		return nil, err
	}

	gameSentEverything := page.Total <= len(page.Items)
	everythingFits := len(page.Items) <= maxIncidents
	incidents := &Incidents{
		Complete: gameSentEverything && everythingFits,
		// An empty list rather than nil, so that it is sent as [] and not as null.
		Open: []Incident{},
	}

	itemsToSend := page.Items[:min(len(page.Items), maxIncidents)]
	for _, item := range itemsToSend {
		isResolved := item.ResolvedAtNs != 0
		if isResolved {
			continue
		}
		incidents.Open = append(incidents.Open, item.toIncident())
	}
	return incidents, nil
}

// toIncident converts an incident from the game's format to the one the service expects.
func (item gameIncident) toIncident() Incident {
	message := item.RootMessage
	if message == "" {
		message = item.SymptomMessage
	}

	return Incident{
		ID:             item.ID,
		Kind:           item.RootKind,
		Band:           item.Band,
		StartedS:       max(0, item.StartedAtNs/int64(time.Second)),
		Message:        truncate(message, maxIncidentMessageLength),
		Customers:      len(item.AffectedCustomerIDs),
		RevenuePerHour: item.RevenueAtRisk,
	}
}

// truncate shortens text to at most maximumLength characters. It counts runes rather than
// bytes, so it never cuts a character in half.
func truncate(text string, maximumLength int) string {
	characters := []rune(text)
	if len(characters) <= maximumLength {
		return text
	}
	return string(characters[:maximumLength])
}

// signature changes when an incident starts, ends or changes severity: the news worth sending
// at once. Customer counts move all the time and can wait for the next report.
func (i *Incidents) signature() string {
	if i == nil {
		return ""
	}

	parts := make([]string, len(i.Open))
	for index, incident := range i.Open {
		parts[index] = fmt.Sprintf("%d/%d/%s", incident.ID, incident.StartedS, incident.Band)
	}

	// Sorted, so that the same incidents in another order are not mistaken for news.
	sort.Strings(parts)
	return strings.Join(parts, " ")
}
