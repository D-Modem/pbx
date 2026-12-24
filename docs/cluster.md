# Clustering and failover

Two or more D-PBX servers can make a cluster. One server is active and
the other servers are standby. When the active server stops, a standby
server becomes active in a few seconds. The phones and the trunks then
use the new active server.

The servers of a cluster are the nodes. Each node:

- sends a heartbeat to each other node at each interval (default 1
  second);
- chooses the active node from the nodes that send heartbeats;
- sends each SIP registration that it gets to all other nodes, so that
  a standby node can ring the phones at once when it becomes active;
- runs a command when its role changes, for example to move a floating
  IP address to the active node.

A standby node does not register the trunks with the providers. When it
becomes active, it registers them.

## Set up a cluster

1. Use the same configuration on all nodes, but with a different
   `node` and `priority` and the other nodes in `peers`.
2. Use one database for all nodes, for example a PostgreSQL or MariaDB
   server with its own replication ([store.md](store.md)). The
   extensions, trunks, user features and call records are then the same
   on all nodes.
3. Put a floating IP address in front of the nodes. The phones and the
   trunks use this address. The `on_active` command adds the address to
   the active node.
4. Let D-PBX bind the SIP socket to the floating address on a node that
   does not have it yet. On Linux, set `net.ipv4.ip_nonlocal_bind=1`.

Node `pbx1`:

    "cluster": {
      "node": "pbx1",
      "listen": "10.0.0.11:7480",
      "peers": [{"name": "pbx2", "addr": "10.0.0.12:7480"}],
      "key": "a-long-random-secret-for-the-cluster",
      "priority": 100,
      "on_active": ["/etc/dpbx/vip", "up"],
      "on_standby": ["/etc/dpbx/vip", "down"]
    }

Node `pbx2` has `"node": "pbx2"`, its own `listen` address, `pbx1` in
`peers` and a lower priority, for example 50.

An example `/etc/dpbx/vip` script:

    #!/bin/sh
    # Adds or removes the floating address of the PBX.
    VIP=10.0.0.10/24
    DEV=eth0
    case "$1" in
    up)   ip addr add "$VIP" dev "$DEV" && arping -c 3 -U -I "$DEV" "${VIP%/*}" ;;
    down) ip addr del "$VIP" dev "$DEV" 2>/dev/null || true ;;
    esac

The `arping` line tells the switches and the routers that the address
moved.

## Settings

| Setting | Default | Description |
| --- | --- | --- |
| `node` | none | The name of this node. It must be different on each node. |
| `listen` | `:7480` | The TCP address for the links from the other nodes |
| `network` | none | A network of `networks` for `listen` ([networks.md](networks.md)). D-PBX keeps the port of `listen`. |
| `peers` | none | The other nodes: `name` (their `node`) and `addr` (their `listen` address) |
| `key` | none | The shared secret of the cluster, 16 characters or more. It is the same on all nodes. |
| `priority` | 0 | The live node with the highest priority becomes active. Two nodes with the same priority sort by name. |
| `preempt` | false | A node with a higher priority takes the active role from a live active node. See [Preempt](#preempt). |
| `interval` | 1 | The seconds between two heartbeats |
| `dead` | 3 × `interval` | The seconds without a heartbeat after which a node is dead. The failover takes this time and one interval. |
| `on_active` | none | The command and its arguments that run when this node becomes active |
| `on_standby` | none | The command and its arguments that run when this node becomes standby, also when it starts as standby |
| `role` | none | `branch` for a branch node. See [Branch survival](#branch-survival). |
| `site` | none | The site of a branch node: a name of `sites` ([sites.md](sites.md)) |
| `survive` | 30 | The seconds without a heartbeat from the head office after which a branch node serves its site. It must be at least `dead`. |
| `check` | none | The SIP addresses (`host:port`) of the head office. A branch node serves its site only when none of them answers a SIP OPTIONS request. |

The commands get `DPBX_NODE` (the name of the node) and `DPBX_ROLE`
(`active` or `standby`) in their environment. A command can run for 30
seconds. A failure goes to the log, and the role changes all the same.

## Branch survival

A branch node is a small D-PBX server at a branch office. It keeps the
phones of the branch working when the WAN link to the head office
stops. This has the same function as Cisco SRST.

- In usual operation, the phones of the branch register to the head
  office. The branch node refuses the phones with 503, so that they
  stay at the head office.
- The head office sends to the branch node the registrations of the
  users of its site, and no other registrations.
- When the branch node gets no heartbeat from the head office for
  `survive` seconds, and no SIP server in `check` answers, it serves
  its site. The phones then register to the branch node, their backup
  server. Calls between the phones of the branch stay on the branch
  node. Other calls go out on the trunks of the branch node, which it
  registers now.
- When a head office node sends heartbeats again, the branch node
  refuses new registrations and calls again. Calls that are up stay
  up. The phones go back to the head office.

A branch node never becomes the active node of the cluster.

### Set up a branch node

1. Add the site to `sites` on all servers ([sites.md](sites.md)).
2. On the head office, add the branch node to `peers` with its site:

   ```json
   "peers": [{"name": "north-branch", "addr": "10.2.0.5:7480", "site": "north"}]
   ```

3. On the branch node, set the role, the site and the SIP address of
   the head office:

   ```json
   "cluster": {
     "node": "north-branch", "key": "the same key on all nodes",
     "role": "branch", "site": "north", "check": ["10.0.0.5:5060"],
     "peers": [{"name": "pbx1", "addr": "10.0.0.5:7480"}]
   }
   ```

4. Give the branch node the SIP users of the site, its trunk or FXO
   line, and the dial plan with the emergency route. The branch node
   does not get the users or the dial plan from the head office.
5. Set the device setting `backup_server` (and `backup_port` if it is
   not the SIP port) of each phone at the branch to the address of the
   branch node ([provisioning.md](provisioning.md#branch-survival)).

These functions stay at the head office: voicemail, the switchboard,
queues and the AI functions. A call to them on a branch node that
serves gets no answer, unless the branch node has its own module.

The branch node does not yet send its call records to the head office
when the link comes back. Read them on the branch node.

## How the active node is chosen

At each heartbeat, each node does these steps:

1. If this node is active, it stays active. If another live node is
   also active, the node with the higher priority stays active, and the
   other node becomes standby.
2. If another live node is active, this node stays standby (without
   `preempt`).
3. Otherwise, the live node with the highest priority becomes active.

A node that starts waits until all other nodes sent a heartbeat, or
for the `dead` time. Thus a node that starts again does not take the
role from the active node.

### Preempt

Without `preempt`, the active node keeps its role until it stops. A
node with a higher priority that starts again stays standby. This keeps
the calls on the active node.

With `preempt` on all nodes, the node with the highest priority always
becomes active when it is live. For one interval, two nodes can be
active.

## What a failover keeps

| Item | After a failover |
| --- | --- |
| SIP registrations of the phones | Kept: each node has a copy. The phones need not register again. |
| Trunk registrations | The new active node registers the trunks. |
| Configuration, extensions, trunks, user features, call records | Kept when all nodes use the same database |
| Voicemail, recordings, faxes, wake-up calls, hot-desk log-ins | Kept when `/var/spool/dpbx` is on shared storage, for example NFS. Otherwise, each node has its own files. |
| Calls in progress | Lost. The callers must call again. |

## Status

- `GET /api/v1/cluster` in the control API gives each node, its role
  and its last heartbeat ([api.md](api.md)).
- `/metrics` gives `dpbx_cluster_node_up` and
  `dpbx_cluster_node_active` for each node ([metrics.md](metrics.md)).
  Make an alert when no node is active, or when a node is down.
- Each change of role is in the log.

## Security

Each frame between two nodes has an HMAC-SHA256 tag with the shared
key, a random number of the link and a sequence number. A host without
the key cannot send heartbeats or registrations. A frame that is sent
again does not pass the check.

The frames are not encrypted. They have the SIP contacts and the
addresses of the phones, but no passwords. Put the links on a private
network or a VPN, and allow TCP port 7480 only from the other nodes.

## Limits

- Calls in progress do not move to the new active node.
- A standby node answers SIP requests that come to its own address. Use
  the floating address for the phones and the trunks.
- Each node keeps the shared state in memory.
