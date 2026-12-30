package browser

import (
	"encoding/json"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

// ConfirmedEffect keeps recovered status reports small. Web content is
// supplied to the model as tool data only, not as a recovered confirmation.
func ConfirmedEffect(name, result string) string {
	type summary struct {
		ID         string                     `json:"id"`
		Status     browsercontract.Status     `json:"status"`
		Controller browsercontract.Controller `json:"controller"`
	}
	var output struct {
		Run summary `json:"run"`
	}
	if json.Unmarshal([]byte(result), &output) != nil || output.Run.ID == "" {
		return name
	}
	data, err := json.Marshal(output.Run)
	if err != nil {
		return name
	}
	return name + " " + string(data)
}
