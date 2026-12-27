holly is not a "type cast" actor but is also not a general purpose programming language.

The goal of holly is to draw on the actor model for the benefits of actors managing state,
using mailboxes and message*state-aware message processing step functions, not necessarily
employing an RPC chatty communication (by including sender and sometimes next actor (not
forced callback) in the chain of calls/processing.

Where holly wishes to deviate from its favorite actor erlang is in the general purpose
necessary dive into recursion, tail and otherwise. This may be an impossible dream and
a Hollywood Hill we won't die on. To shoot for this star, holly should have minimally
the following:

A. actors playing archetypes. The test and developer understanding of an actor's role
is helped by its archetype. Archetypes include but are not limited to: coordinator,
projector, statem, saga.

B. internal actors (wanted to call these props but that will be confusing when we employ
property testing) do not have cross-node mailboxes and messages can only be added to
their mailboxes by actors that state that they use the internal actor. internal actors
do manage their own state but may manage per user state if they deem that useful.

C. Supervision is a one-size-fits-all approach. Unless you are in internal actor,
you join the actors guild and you remain up and distributed according to your configured
distribution.

D. Distribution is by a commonly required aspect of messages received by actors. Each
message is required to include { sender: Actor, receiver: Actor, identifiers: []String,
payload: MessagePayload }

E. MessagePayloads are protobuf.


Common utility actors are provided by the guild, to include minimally the following:

A. ActorStorage
B. RestInbound
C. RestOutbound
D. GrpcInbound
E. GrpcOutbound
F. StdOut
G. StdErr

A holly Go interface is used to develop additional utilities such as PostgresDriver.

holly also borrows some syntax and inspiration from TLA+, so actors can maintain
set state via \/ for union, \/= for appending to a set, /\ for intersection.

Syntax
```
actor UserOnboarding : Coordinator {
    uses StdOut
    uses LinuxProvisioner
    uses AuthnProvisioner
    uses AuthzProvisioner
    uses ./AckTracker
    uses ./NewUserMsgToSimple
    uses ./NewUserMsgToId

    (_ : Init) {
        ids = {}
        attempts = #[]
        inProcess = #[]
        provisioners = [
            (LinuxProvisioner, ./NewUserMsgToSimple),
            (AuthnProvisioner, ./NewUserMsgToSimple),
            (AuthzProvisioner, ./NewUserMsgToId),
        ]
    }

    (msg : NewUserMsg) when msg.id \in inProcess {
        msg.sender ! Error{ status: conflict, reason: "already in process" }
    }
    (msg : NewUserMsg) when msg.id \in ids {
        msg.sender ! Error{ status: conflict, reason: "already exists" }
    }
    (msg : NewUserMsg) {
        StdOut ! LogMsg { content: "processing ${msg.id}" }

        attempts[msg.id] += 1
        msg.attempt = attempts[msg.id]
        inProcess[msg.id] = msg.attempt
        cue 5 seconds {
            ! Timeout{ id: msg.id, next: msg.sender, time: 5 seconds, reason: "provisioners did not complete"  }
        }

        AckTracker ! AcksToProcess{ id: msg.id, processed: 0, total: #provisioners, next: msg.sender }
        (provisioner, mapper) \in provisioners {
            mapperMsg = copy msg
            mapperMsg.next = provisioner
            mapper ! mapperMsg
        }
    }

    (msg : Complete) when msg.id \in inProcess and msg.attempt = inProcess[msg.id] {
        inProcess -= msg.id
        ids \/= msg.id
        AckTracker ! AcksProcessed { id: msg.id }
        StdOut ! LogMsg { content: "processed ${msg.id}" }
        msg.next ! Success { status: created, reason: "${msg.id} created" }
    }

    (msg : Cancel) when msg.id \in inProcess and msg.attempt = inProcess[msg.id] {
        inProcess -= msg.id
        AckTracker ! AcksProcessed { id: msg.id }
        StdOut ! LogMsg { content: "cancelled ${msg.id}" }
        msg.next ! Error { status: internalError, reason: msg.reason }
    }

    (msg : Timeout) when msg.id \in inProcess and msg.attempt = inProcess[msg.id] {
        inProcess -= msg.id
        AckTracker ! AcksProcessed { id: msg.id }
        StdOut ! LogMsg { content: "timedout ${msg.id}" }
        msg.next ! Error { status: timeout, reason: msg.reason }
    }

    internal actor AckTracker {
        (_ : Init) {
            toProcess = #[]
        }

        (msg : AcksProcessed) when msg.id \in toProcess and msg.attempt = toProcess[msg.id].attempt {
            toProcess -= msg.id
        }

        (msg : AcksToProcess) {
            toProcess[msg.id] = msg
        }

        (ack : Ack) when ack.id \notin toProcess or ack.attempt != toProcess[ack.id].attempt {}
        (ack : Ack) with toProcessMsg = toProcess[ack.id] when toProcessMsg.total = toProcessMsg.processed + 1 {
            toProcessMsg.sender ! Complete { id: ack.id, next: toProcessMsg.next }
        }
        (ack : Ack) {
            toProcess[ack.id].processed += 1
        }

        (nack : Nack) when nack.id \notin toProcess or nack.attempt != toProcess[nack.id].attempt {}
        (nack : Nack) {
            toProcessMsg = toProcess[nack.id]
            toProcessMsg.sender ! Cancel { id: nack.id, status: internalError, reason: nack.reason, next: toProcessMsg.next }
        }
    }

    internal actor NewUserMsgToSimple {
        (msg : NewUserMsg) {
            msg.next ! NewUserMsg{
                sender: msg.sender,
                next: UserOnboarding/AckTracker,
                id: msg.id,
                ln: msg.ln,
                sn: msg.sn,
                email: msg.email,
            }
        }
    }

    internal actor NewUserMsgToId {
        (msg : NewUserMsg) {
            msg.next ! NewUserMsg{
                sender: msg.sender,
                next: UserOnboarding/AckTracker,
                id: msg.id,
            }
        }
    }
}

internal actor LinuxProvisioner : Fulfiller {
    (msg : NewUserMsg) {
        ...
        msg.next ! Ack { id: msg.id }
    }
}

internal actor AuthnProvisioner : Fulfiller {
    (msg : NewUserMsg) {
        ...
        msg.next ! Ack { id: msg.id }
    }
}

internal actor AuthzProvisioner : Fulfiller {
    (msg : NewUserMsg) {
        ...
        msg.next ! Nack { id: msg.id, reason: "Authz system unavailable" }
    }
}
```
