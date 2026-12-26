# Metrics (Prometheus)

D-PBX serves its call counts and the state of the switch at `/metrics`,
in the text format of Prometheus. Prometheus reads the values at an
interval and keeps them. With Grafana or the Prometheus alert manager,
you can then:

- See graphs of calls, queues and trunks over days and months.
- Get an alert when a trunk stops taking calls, a queue has a long
  wait, or the phones lose their registrations.
- Compare the busy hours to plan the number of trunk channels.

The wallboard of the web GUI shows the same values now
([web.md](web.md#wallboard)). The metrics keep the history.

## Turn on the metrics

Add a `"metrics"` object to the configuration file:

    "metrics": {
      "listen": "127.0.0.1:9180",
      "allow": ["10.0.5.0/24"],
      "token": "a-long-random-value"
    }

| Setting | Default | Description |
| --- | --- | --- |
| `listen` | `127.0.0.1:9180` | The address and port of the server |
| `network` | none | The network of the server, usually the management network. D-PBX uses the address of the network and the port of `listen` ([networks.md](networks.md)). |
| `allow` | The private networks and the loopback addresses | The networks that can read the metrics. Other addresses get `403`. |
| `token` | none | If set, a request must have the header `Authorization: Bearer TOKEN`. Other requests get `401`. |

A change to `"metrics"` needs a restart.

The Prometheus configuration:

    scrape_configs:
      - job_name: dpbx
        authorization:
          credentials: a-long-random-value
        static_configs:
          - targets: ["10.0.5.2:9180"]

## Metrics

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `dpbx_active_calls` | gauge | `origin` | The calls in progress. `origin` is `trunk` (from a trunk), `user` (from a phone that logged in) or `anonymous`. |
| `dpbx_active_trunk_calls` | gauge | `trunk` | The calls in progress from each trunk |
| `dpbx_registrations` | gauge | | The SIP registrations that did not expire |
| `dpbx_hotdesk_logins` | gauge | | The users at shared phones ([features.md](features.md#hot-desking)) |
| `dpbx_cluster_node_up` | gauge | `node` | 1 if the node of the cluster sends heartbeats. Only with a cluster ([cluster.md](cluster.md)). |
| `dpbx_cluster_node_active` | gauge | `node` | 1 if the node has the active role. Only with a cluster. |
| `dpbx_site_kbps` | gauge | `site` | The bandwidth in kbit/s that the calls of each site use on its WAN link. Only with sites ([sites.md](sites.md)). |
| `dpbx_site_limit_kbps` | gauge | `site` | The bandwidth limit of each site; 0 for no limit. Only with sites. |
| `dpbx_site_legs` | gauge | `site` | The call legs on the WAN link of each site. Only with sites. |
| `dpbx_queue_waiting` | gauge | `queue` | The callers that wait in each queue |
| `dpbx_queue_longest_wait_seconds` | gauge | `queue` | The longest wait in each queue |
| `dpbx_queue_members` | gauge | `queue`, `state` | The members of each queue: `state` is `idle`, `busy` (on a call or ringing), `paused` or `wrapup` |
| `dpbx_queue_service_level_percent` | gauge | `queue` | The live service level of each queue ([queues.md](queues.md#service-level)). No sample before the first call of the window. |
| `dpbx_alarms` | gauge | `severity` | The active alarms of each level: `critical`, `major`, `minor` and `warning` ([alarms.md](alarms.md)) |
| `dpbx_conference_members` | gauge | `room` | The members of each conference room |
| `dpbx_calls_total` | counter | `origin`, `disposition`, `mode` | The calls that ended. `disposition` is `answered`, `busy`, `no-answer` or `failed`. `mode` is `voice` or `data`. |
| `dpbx_trunk_calls_total` | counter | `trunk`, `disposition` | The calls from each trunk that ended |
| `dpbx_call_duration_seconds` | histogram | | The talk time of answered calls |
| `dpbx_call_answer_seconds` | histogram | | The time from the start of a call to its answer |
| `dpbx_call_mos` | histogram | | The estimated MOS of each leg of a voice call ([cdr.md](cdr.md#call-quality)). Bounds 2.6, 3.1, 3.6, 4.0, 4.3, 4.5. |
| `dpbx_start_time_seconds` | gauge | | The time when D-PBX started, in seconds since 1970 |
| `go_goroutines` | gauge | | The goroutines of the process |

The counters start at 0 when D-PBX starts. Prometheus functions such as
`rate()` and `increase()` correct for a restart.

## Examples

The calls from trunks each minute, by trunk:

    sum by (trunk) (increase(dpbx_trunk_calls_total[1m]))

The part of the calls from trunks that nobody answered, in the last
hour:

    sum(increase(dpbx_trunk_calls_total{disposition!="answered"}[1h]))
      / sum(increase(dpbx_trunk_calls_total[1h]))

An alert when a caller waits for more than 2 minutes:

    - alert: QueueWait
      expr: dpbx_queue_longest_wait_seconds > 120
      for: 1m

An alert when the registrations fall by half in 10 minutes, for
example after a network failure:

    - alert: RegistrationsLost
      expr: dpbx_registrations < 0.5 * max_over_time(dpbx_registrations[10m])
