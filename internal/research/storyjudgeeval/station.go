package storyjudgeeval

import (
	"encoding/json"

	"github.com/AntSan813/rill/internal/domain"
)

// Station is an evaluation snapshot of Channel, including its projected brief.
// The application deliberately omits that projection from stored channel JSON.
type Station domain.Channel

func (station Station) MarshalJSON() ([]byte, error) {
	type fields domain.Channel
	return json.Marshal(struct {
		fields
		ProducerBrief *domain.ProducerBrief `json:"producer_brief,omitempty"`
	}{fields: fields(station), ProducerBrief: station.ProducerBrief})
}

func (station *Station) UnmarshalJSON(raw []byte) error {
	type fields domain.Channel
	var input struct {
		fields
		ProducerBrief *domain.ProducerBrief `json:"producer_brief,omitempty"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return err
	}
	value := domain.Channel(input.fields)
	value.ProducerBrief = input.ProducerBrief
	*station = Station(value)
	return nil
}
