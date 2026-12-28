package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// maxIncidents matches MAX_INCIDENTS in packages/protocol.
const maxIncidents = 200

// Incident is an open incident as it is sent. It matches Incident in packages/protocol.
type Incident struct {
	ID             int64   `json:"id"`
	Kind           string  `json:"kind"`
	Band           string  `json:"band"`
	StartedS       int64   `json:"startedS"`
	Message        string  `json:"message"`
	Customers      int     `json:"customers"`
	RevenuePerHour float64 `json:"revenuePerHour"`
}

// Incidents is every open incident. Complete is false when there were too many to send.
type Incidents struct {
	Complete bool       `json:"complete"`
	Open     []Incident `json:"open"`
}

// Incidents reads what is open now.
func (g *Game) Incidents(ctx context.Context) (*Incidents, error) {
	var page struct {
		Total int `json:"total"`
		Items []struct {
			ID         int64   `json:"id"`
			Kind       string  `json:"root_kind"`
			Band       string  `json:"band"`
			StartedNs  int64   `json:"started_at_ns"`
			ResolvedNs int64   `json:"resolved_at_ns"`
			Message    string  `json:"root_message"`
			Symptom    string  `json:"symptom_message"`
			Customers  []int64 `json:"affected_customer_ids"`
			Revenue    float64 `json:"revenue_at_risk_per_hour_dollars"`
		} `json:"items"`
	}
	if err := g.getJSON(ctx, fmt.Sprintf("/api/v1/incidents?limit=%d", maxIncidents), &page); err != nil {
		return nil, err
	}
	out := &Incidents{Complete: page.Total <= len(page.Items) && len(page.Items) <= maxIncidents, Open: []Incident{}}
	for _, i := range page.Items[:min(len(page.Items), maxIncidents)] {
		if i.ResolvedNs != 0 {
			continue
		}
		message := i.Message
		if message == "" {
			message = i.Symptom
		}
		if r := []rune(message); len(r) > 300 {
			message = string(r[:300])
		}
		out.Open = append(out.Open, Incident{i.ID, i.Kind, i.Band, max(0, i.StartedNs/int64(time.Second)), message, len(i.Customers), i.Revenue})
	}
	return out, nil
}

// signature changes when an incident starts, ends or changes severity: the news worth sending
// at once. Customer counts move all the time and can wait for the next report.
func (i *Incidents) signature() string {
	if i == nil {
		return ""
	}
	parts := make([]string, len(i.Open))
	for n, x := range i.Open {
		parts[n] = fmt.Sprintf("%d/%d/%s", x.ID, x.StartedS, x.Band)
	}
	sort.Strings(parts)
	return strings.Join(parts, " ")
}
