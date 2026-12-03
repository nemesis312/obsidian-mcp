# Beta notes

The Orion gateway allows 120 requests per minute for each client.

A client that goes over that rate limit has its next handshake refused,
and stays locked out for 45 seconds.

Acme Corp measured the limit in March, using the same partner accounts as
in the alpha notes.
