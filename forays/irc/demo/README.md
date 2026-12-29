# Demo: three clients, one bad actor

`irc-bad-actor.cast` is an [asciinema](https://asciinema.org) recording (60 s) of the holly
IRC server with three real TCP clients in `#demo`.

- **alice** and **bob** chat with numbered messages, and each checks that every message
  from the other arrives once and in order.
- **mallory** is the bad actor, over and over:
  1. a *slow consumer*: she joins with a 1 KB receive buffer and reads nothing while alice
     and bob chat fast, until the server drops her (`Max SendQ exceeded`);
  2. a *silent client*: she rejoins under the same nick, says nothing, answers no PING,
     then slams the connection shut with a TCP reset (`Connection closed`).
- The server runs in process with a 2 s ping period and a 64 KB SendQ so each cycle fits in
  about 9 s; the defaults are 60 s and 512 KB.

Every 3 s a `health` line shows each chatter's counts, gaps and worst latency, and the
server's open connections and live actors. The run ends with a summary and a verdict, and
exits 1 if alice or bob lost, repeated or reordered a message, were dropped, or if any
connection or actor was left behind once everyone left.

Replay: `asciinema play irc-bad-actor.cast`. Re-record:

    go build -o /tmp/hollydemo ./examples/irc/cmd/hollydemo
    asciinema rec -c "/tmp/hollydemo -duration 60s" irc-bad-actor.cast

Run it without recording: `go run ./examples/irc/cmd/hollydemo -duration 30s`
(`-fast` is the chat rate per chatter, in messages per second, while mallory is slow).
