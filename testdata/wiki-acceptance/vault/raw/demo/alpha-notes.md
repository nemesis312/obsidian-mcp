# Alpha notes

The Orion gateway authenticates every client with a three-step handshake:
hello, challenge and proof.

The handshake timeout is 30 seconds. A client that has not sent its proof
by then is dropped and must start again.

Acme Corp runs the Orion gateway for its partners and wrote these notes
after the March rollout.

There is a typo in this file on purpose: the word "authenticatse" below.

Clients authenticatse once per connection, not once per request.
