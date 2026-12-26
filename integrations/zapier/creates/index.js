// The actions: each one sends one request to the control API.
"use strict";

const { apiAction } = require("../lib");

// enc encodes a path part.
const enc = encodeURIComponent;

module.exports = [
  apiAction({ key: "click_to_call", noun: "Call", label: "Call a Number", description: "Rings a phone, and calls the number when the phone answers.",
    fields: [
      { key: "target", label: "Phone", required: true, helpText: "What to ring first, for example `sip:201`." },
      { key: "exten", label: "Number", required: true, helpText: "The number to call." },
      { key: "ring", label: "Ring time (seconds)", type: "integer", required: false },
    ],
    method: "POST", path: () => "/originate",
    body: (d) => ({ target: d.target, exten: d.exten, ...(d.ring ? { ring: Number(d.ring) } : {}) }) }),
  apiAction({ key: "end_call", noun: "Call", label: "End a Call", description: "Ends a call that runs now.",
    fields: [{ key: "id", label: "Call ID", required: true }],
    method: "DELETE", path: (d) => `/calls/${enc(d.id)}` }),
  apiAction({ key: "open_door", noun: "Door", label: "Open a Door", description: "Opens a door of a door phone.",
    fields: [{ key: "name", label: "Door", required: true }],
    method: "POST", path: (d) => `/doors/${enc(d.name)}/open` }),
  apiAction({ key: "send_alert", noun: "Alert", label: "Send an Alert", description: "Sends a mass notification of app.alert.",
    fields: [{ key: "name", label: "Alert", required: true }],
    method: "POST", path: (d) => `/alerts/${enc(d.name)}/send` }),
  apiAction({ key: "set_schedule", noun: "Schedule", label: "Set Office Hours", description: "Opens or closes a time condition schedule now.",
    fields: [
      { key: "name", label: "Schedule", required: true },
      { key: "override", label: "State", required: true, choices: { open: "Open", closed: "Closed", auto: "Follow the schedule", toggle: "Toggle" } },
    ],
    method: "PUT", path: (d) => `/schedules/${enc(d.name)}`, body: (d) => ({ override: d.override }) }),
  apiAction({ key: "add_reminder", noun: "Reminder", label: "Add a Reminder Call", description: "Adds a reminder call to a user.",
    fields: [
      { key: "user", label: "User", required: true },
      { key: "at", label: "Time", type: "datetime", required: true },
      { key: "text", label: "Text", required: true },
    ],
    method: "POST", path: () => "/reminders", body: (d) => ({ user: d.user, at: d.at, text: d.text }) }),
  apiAction({ key: "add_campaign_numbers", noun: "Campaign", label: "Add Numbers to a Campaign", description: "Adds numbers to an outbound campaign.",
    fields: [
      { key: "name", label: "Campaign", required: true },
      { key: "numbers", label: "Numbers", list: true, required: true },
    ],
    method: "POST", path: (d) => `/campaigns/${enc(d.name)}/numbers`, body: (d) => ({ numbers: [].concat(d.numbers) }) }),
  apiAction({ key: "pause_agent", noun: "Agent", label: "Pause or Resume an Agent", description: "Pauses a queue member in all its queues, or ends the pause.",
    fields: [
      { key: "target", label: "Member", required: true, helpText: "For example `sip:201`." },
      { key: "paused", label: "Paused", type: "boolean", required: true },
    ],
    method: "PUT", path: (d) => `/queues/members/${enc(d.target)}`, body: (d) => ({ paused: d.paused === true || d.paused === "true" }) }),
];
