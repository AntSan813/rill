package api

import (
	"testing"

	"github.com/AntSan813/rill/internal/store"
)

func TestProductionStationRowsLabelMissingStations(t *testing.T) {
	rows := productionStationRows([]store.StationProduction{
		{StationID: "deleted", PayerID: "platform", Totals: store.AttemptTotals{Charged: 1}},
		{PayerID: "platform", Totals: store.AttemptTotals{Charged: 2}},
	}, nil, "admin")
	if len(rows) != 2 || rows[0].Name != "No station" || rows[0].Totals.Charged != 2 || rows[1].Name != "Deleted station" || rows[1].StationID != "deleted" {
		t.Fatalf("missing station labels or charges changed: %+v", rows)
	}
}
