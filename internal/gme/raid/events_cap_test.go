package raid

import (
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/gme"
)

// GAME-3: a request with thousands of events keeps only the first KMaxEventsPerRequest.
func TestReadEventsCapped(t *testing.T) {
	var rows []string
	for i := 1; i <= 1000; i++ {
		rows = append(rows, `{"o96QPNZn":"`+strconv.Itoa(i)+`","NH65Wj0f":"1","xIB0C8PN":""}`)
	}
	events := ReadEvents(gme.NewRaidRequest(`{"QP4cwt7n":[` + strings.Join(rows, ",") + `]}`))
	if len(events) != KMaxEventsPerRequest || events[0].ID != 1 || events[len(events)-1].ID != KMaxEventsPerRequest {
		t.Fatalf("events = %d (first %v)", len(events), events[0])
	}
	few := ReadEvents(gme.NewRaidRequest(`{"QP4cwt7n":[{"o96QPNZn":"1"},{"o96QPNZn":"-1"},{"o96QPNZn":"2"}]}`))
	if len(few) != 2 {
		t.Fatalf("few events = %v", few)
	}
}
