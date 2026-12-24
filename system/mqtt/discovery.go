package mqtt

import (
	"encoding/json"
	"regexp"
)

// device is the Home Assistant device of all entities.
func (b *Bridge) device() map[string]any {
	return map[string]any{"identifiers": []string{"dpbx_" + b.cfg.ClientID}, "name": "D-PBX", "manufacturer": "D-Modem", "model": "D-PBX"}
}

// objectID is what a Home Assistant object ID can have.
var objectID = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// entity returns the discovery message of one entity.
//
//   - component: "sensor", "binary_sensor", "select" or "button".
//   - id: the object ID, unique in D-PBX.
//   - fields: the fields of the component.
func (b *Bridge) entity(component, id string, fields map[string]any) Message {
	uid := objectID.ReplaceAllString(b.cfg.ClientID+"_"+id, "_")
	fields["unique_id"] = uid
	fields["object_id"] = uid
	fields["device"] = b.device()
	fields["availability_topic"] = b.topic("status")
	payload, _ := json.Marshal(fields)
	return Message{Topic: b.cfg.DiscoveryPrefix + "/" + component + "/" + uid + "/config", Payload: payload, Retain: true}
}

// discovery returns the discovery messages (MQTT discovery of Home
// Assistant): sensors of the active calls and the last caller, a
// binary sensor of each schedule, and with "control" a select of each
// schedule and a button of each door.
func (b *Bridge) discovery() []Message {
	out := []Message{
		b.entity("sensor", "active_calls", map[string]any{
			"name": "Active calls", "state_topic": b.topic("calls", "active"), "state_class": "measurement", "icon": "mdi:phone-in-talk"}),
		b.entity("sensor", "last_caller", map[string]any{
			"name": "Last caller", "state_topic": b.topic("calls", "last"), "value_template": "{{ value_json.from }}",
			"json_attributes_topic": b.topic("calls", "last"), "icon": "mdi:phone-incoming"}),
	}
	if b.deps.Schedules != nil {
		for _, s := range b.deps.Schedules() {
			state := b.topic("schedule", s.Name, "state")
			out = append(out, b.entity("binary_sensor", "schedule_"+s.Name, map[string]any{
				"name": "Schedule " + s.Name + " open", "state_topic": state,
				"value_template": "{{ 'ON' if value_json.open else 'OFF' }}", "icon": "mdi:store-clock"}))
			if b.cfg.Control {
				out = append(out, b.entity("select", "schedule_"+s.Name+"_mode", map[string]any{
					"name": "Schedule " + s.Name + " mode", "state_topic": state, "value_template": "{{ value_json.override }}",
					"command_topic": b.topic("schedule", s.Name, "set"), "options": []string{"auto", "open", "closed"}}))
			}
		}
	}
	if b.cfg.Control && b.deps.Alerts != nil {
		for _, a := range b.deps.Alerts() {
			out = append(out, b.entity("button", "alert_"+a, map[string]any{
				"name": "Alert " + a, "command_topic": b.topic("alert", a, "send"), "payload_press": "send", "icon": "mdi:alarm-light"}))
		}
	}
	if b.cfg.Control && b.deps.Doors != nil {
		for _, d := range b.deps.Doors() {
			out = append(out, b.entity("button", "door_"+d, map[string]any{
				"name": "Open " + d, "command_topic": b.topic("door", d, "open"), "payload_press": "open", "icon": "mdi:door-open"}))
		}
	}
	return out
}
