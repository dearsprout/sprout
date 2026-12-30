package connector

import (
	"encoding/json"
	"slices"
)

var mapOperations = map[string]operation{
	"current_location": {validate: device("", "", nil), live: liveLocation},
	"search": {validate: device("query", "near radiusMeters limit", func(f fields) bool {
		return f.place("near") && f.number("radiusMeters", 1, 200000, false) && f.number("limit", 1, 50, true)
	}), live: livePlaces},
	"directions": {validate: device("to mode", "from departAt arriveAt", validDirections), live: liveDirections},
}

func validDirections(f fields) bool {
	if !f.place("from") || !f.place("to") || !slices.Contains([]string{"walk", "drive", "transit"}, f.text("mode")) || f["departAt"] != nil && f["arriveAt"] != nil {
		return false
	}
	for _, k := range []string{"departAt", "arriveAt"} {
		if _, ok := deviceDate(f.text(k), false); f[k] != nil && !ok {
			return false
		}
	}
	return true
}

func (f fields) place(k string) bool {
	if f[k] == nil {
		return true
	}
	obj, err := parseObject(f[k])
	v := fields(obj)
	return err == nil && (v.shape("text", "") && validIDText(v.text("text")) || v.shape("latitude longitude", "") && v.number("latitude", -90, 90, false) && v.number("longitude", -180, 180, false))
}

type location struct {
	Name      string   `json:"name,omitempty"`
	Address   string   `json:"address,omitempty"`
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
	Accuracy  *float64 `json:"accuracyMeters,omitempty"`
	Category  string   `json:"category,omitempty"`
	Phone     string   `json:"phone,omitempty"`
	URL       string   `json:"url,omitempty"`
	Distance  *float64 `json:"distanceMeters,omitempty"`
	MapsURL   string   `json:"mapsUrl,omitempty"`
}

func (l *location) limit() bool {
	l.Name = clip(l.Name, 200)
	l.Address = clip(l.Address, 300)
	l.Category = clip(l.Category, 80)
	l.Phone = clip(l.Phone, 40)
	l.URL = safeLink(l.URL)
	l.MapsURL = safeLink(l.MapsURL)
	return l.Latitude != nil && *l.Latitude >= -90 && *l.Latitude <= 90 && l.Longitude != nil && *l.Longitude >= -180 && *l.Longitude <= 180
}

func liveLocation(reply *deviceReply, out map[string]any) (json.RawMessage, error) {
	var l location
	if json.Unmarshal(reply.raw, &l) != nil || !l.limit() || l.Accuracy == nil {
		return nil, ErrResponseWithheld
	}
	return json.Marshal(location{Name: l.Name, Address: l.Address, Latitude: l.Latitude, Longitude: l.Longitude, Accuracy: l.Accuracy})
}

func livePlaces(reply *deviceReply, out map[string]any) (json.RawMessage, error) {
	if reply.Places == nil {
		return nil, ErrResponseWithheld
	}
	places := reply.Places[:min(50, len(reply.Places))]
	for i := range places {
		if !places[i].limit() {
			return nil, ErrResponseWithheld
		}
	}
	addItems(out, "places", places, len(places) < len(reply.Places))
	return nil, nil
}

func liveDirections(reply *deviceReply, out map[string]any) (json.RawMessage, error) {
	var d struct {
		From     string   `json:"from"`
		To       string   `json:"to"`
		Mode     string   `json:"mode"`
		Duration *float64 `json:"durationSeconds"`
		Distance *float64 `json:"distanceMeters,omitempty"`
		Depart   string   `json:"departAt,omitempty"`
		Arrive   string   `json:"arriveAt,omitempty"`
		Steps    []string `json:"steps,omitempty"`
		URL      string   `json:"mapsUrl"`
	}
	if json.Unmarshal(reply.raw, &d) != nil || d.Duration == nil || *d.Duration < 0 {
		return nil, ErrResponseWithheld
	}
	d.From = clip(d.From, 200)
	d.To = clip(d.To, 200)
	d.Mode = clip(d.Mode, 12)
	d.URL = safeLink(d.URL)
	d.Depart = clip(d.Depart, 40)
	d.Arrive = clip(d.Arrive, 40)
	d.Steps = d.Steps[:min(60, len(d.Steps))]
	for i := range d.Steps {
		d.Steps[i] = clip(d.Steps[i], 300)
	}
	return json.Marshal(d)
}
