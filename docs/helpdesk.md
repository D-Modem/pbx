# Helpdesk tickets

D-PBX can open a ticket in your helpdesk when a customer calls and
nobody answers, or leaves a voicemail message. The support team then
calls the customer back from the ticket queue, and no call is lost.

The helpdesks are Zendesk, Freshdesk, ServiceNow and Jira Service
Management (or Jira).

## Example

```json
"helpdesk": [
  {
    "type": "zendesk",
    "url": "https://example.zendesk.com",
    "user": "agent@example.com",
    "token": "<API token>",
    "numbers": ["15552234567"]
  }
]
```

Each item of the list is one helpdesk. D-PBX opens a ticket in each
helpdesk that wants the notice.

## Settings

| Key | Default | Meaning |
| --- | --- | --- |
| `type` | none | `zendesk`, `freshdesk`, `servicenow` or `jira` |
| `url` | none | The address of the helpdesk. It must be `https`. |
| `user` | none | The account. See the table below. |
| `token` | none | The API token, the API key or the password. See the table below. |
| `project` | none | Jira: the project key, for example `SUP`. Jira needs it. |
| `issue_type` | `Task` | Jira: the issue type, for example the request type of your service project |
| `group` | none | The group that gets the tickets: the group ID (Zendesk, Freshdesk) or the assignment group (ServiceNow) |
| `notices` | `missed`, `voicemail` | The notices that open a ticket: `missed`, `voicemail`, `emergency`, `quality`, `call`, `alert`, `survey`, `analytics`, `alarm` (one ticket for each new alarm of [alarms.md](alarms.md)) |
| `numbers` | all | Only calls to these numbers, or messages in these mailboxes, open a ticket |
| `min_mos` | 3.5 | For `quality`: a call under this MOS |
| `prefix` | none | The text before each subject, for example the name of the site |

The account of each helpdesk:

| Type | `url` | `user` | `token` |
| --- | --- | --- | --- |
| `zendesk` | `https://<company>.zendesk.com` | The email of an agent | An API token (Admin Center, Apps and integrations, Zendesk API) |
| `freshdesk` | `https://<company>.freshdesk.com` | Not used | The API key of an agent (Profile settings) |
| `servicenow` | `https://<instance>.service-now.com` | A user with the role to make incidents | The password of the user |
| `jira` | `https://<company>.atlassian.net` | The email of the account | An API token (id.atlassian.com, Security) |

## The tickets

The notices are the same as the notices of the chat alerts
([chat-alerts.md](chat-alerts.md)). The subject is one line, for
example "Missed call from +15550001111 to 15552234567 at 14:05". The
text has the caller, the number and the time.

| Type | What D-PBX makes |
| --- | --- |
| `zendesk` | A ticket with the tags `dpbx` and the notice, by the voice channel |
| `freshdesk` | A ticket with the phone source. The caller is the requester. |
| `servicenow` | An incident with the contact type "phone" |
| `jira` | An issue with the labels `dpbx` and the notice |

If the helpdesk is not available, D-PBX tries again two times, and then
writes a warning to the log.
