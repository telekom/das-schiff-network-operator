---
title: CRA-VSR Agent Configuration
description: >-
  Environment variables of the CRA-VSR agent and the SSH settings of its
  NETCONF client.
---

# CRA-VSR Agent Configuration

The `agent-cra-vsr` DaemonSet configures the 6WIND Virtual Service Router (VSR)
on its node over NETCONF on SSH. It reads these environment variables at start:

| Variable | Required | Meaning |
|----------|----------|---------|
| `CRA_URL` | yes | Comma-separated `host:port` list of the router's NETCONF endpoints, e.g. `169.254.33.1:830`. |
| `CRA_TIMEOUT` | yes | Timeout per NETCONF operation as a Go duration, e.g. `30s`. |
| `CRA_USER` | yes | NETCONF user name. |
| `CRA_PRIVATE_KEY_FILE` | one of the two | Path of an unencrypted OpenSSH or PEM private key. The client authenticates with this key only. |
| `CRA_PASSWORD_FILE` | one of the two | Path of a file that holds the NETCONF password (trailing newlines are removed). Used only when `CRA_PRIVATE_KEY_FILE` is unset. |
| `CRA_KNOWN_HOSTS` | yes | Path of an OpenSSH `known_hosts` file with the router's host key. |
| `CRA_SSH_MIN_RSA_HOST_KEY_BITS` | no | Smallest accepted RSA host key, default `3072`. **Opt-out, not PSA-compliant below 3072.** |
| `CRA_SSH_LEGACY_ALGORITHMS` | no | `true` uses the `golang.org/x/crypto/ssh` default algorithms instead of the lists below. **Opt-out, not PSA-compliant.** |

## Credentials

The agent refuses to start when neither `CRA_PRIVATE_KEY_FILE` nor
`CRA_PASSWORD_FILE` is set, when the file is missing, cannot be parsed, or has a
mode wider than `0600` (any group or other permission, or the owner execute bit).
Neither the key nor the password appears in a log line or error message.
The agent reads the credential file once at start: after replacing the key or the
password, restart the agent Pod.

The default manifest (`config/agent-cra-vsr/agent.yaml`) mounts the host file
`/etc/cra/netconf/id_ecdsa` read-only at the same path and sets
`CRA_PRIVATE_KEY_FILE` to it and `CRA_USER=nwop`. Node provisioning must create
that key pair (ECDSA P-384) and the user `nwop` with the public key on the router;
the agent does neither. VSR 3.12 accepts such a key.

The manifest mounts only this file, not the directory, because other files there
can hold secrets that the agent does not need. The volume uses `type: File`: on a
node without the key the Pod stays in `ContainerCreating`, and its event
`hostPath type check failed` names the missing file.

!!! warning "Breaking change"
    `CRA_PASSWORD` is no longer read and the default manifest expects
    `/etc/cra/netconf/id_ecdsa`. Roll out a release with this agent only after
    the nodes carry an enrolled key (or after switching to `CRA_PASSWORD_FILE`).

### Migrating from `CRA_PASSWORD`

`CRA_PASSWORD` is no longer read. An agent that still has only `CRA_PASSWORD`
set exits at start with an error that names `CRA_PASSWORD_FILE`. Choose one:

- **Key authentication (default):** provide `/etc/cra/netconf/id_ecdsa` on
  the node and enrol its public key for the NETCONF user on the router.
- **Password authentication (opt-out for routers without key support):** write
  the password to a file with mode `0600` (or `0400`), e.g.
  `/etc/cra/netconf/password`. In the DaemonSet, replace `CRA_PRIVATE_KEY_FILE`
  by `CRA_PASSWORD_FILE`, mount the password file instead of the key, and set the
  user that has the password (`admin` in this example):

  ```yaml
  - op: test
    path: /spec/template/spec/containers/0/env/2/name
    value: CRA_USER
  - op: replace
    path: /spec/template/spec/containers/0/env/2/value
    value: admin
  - op: test # fails the build if the env order changed
    path: /spec/template/spec/containers/0/env/3/name
    value: CRA_PRIVATE_KEY_FILE
  - op: replace
    path: /spec/template/spec/containers/0/env/3
    value:
      name: CRA_PASSWORD_FILE
      value: /etc/cra/netconf/password
  - op: test
    path: /spec/template/spec/containers/0/volumeMounts/2/name
    value: cra-netconf-key
  - op: replace
    path: /spec/template/spec/containers/0/volumeMounts/2/mountPath
    value: /etc/cra/netconf/password
  - op: test
    path: /spec/template/spec/volumes/2/name
    value: cra-netconf-key
  - op: replace
    path: /spec/template/spec/volumes/2/hostPath/path
    value: /etc/cra/netconf/password
  ```

  When mounting the password from a Kubernetes Secret instead, set
  `defaultMode: 0400` on the volume; the Secret default `0644` is refused.
  Do not set a pod-level `fsGroup` for the agent: it adds group read to
  projected files (`0440`), which the agent refuses as well.

Remove `CRA_PASSWORD` from the manifest. While a file variable is set, a left-over
`CRA_PASSWORD` is ignored and logged.

## Host key verification

The agent refuses to start when `CRA_KNOWN_HOSTS` is unset, when the file cannot
be read, or when it has no entry for one of the `CRA_URL` endpoints. Entries for
a port other than 22 use the `[host]:port` form:

```text
[169.254.33.1]:830 ssh-rsa AAAAB3NzaC1yc2EAAAADAQAB...
```

Collect the key on the node with `ssh-keyscan -p 830 169.254.33.1` and compare its fingerprint with the router's console before trusting it.

At every connect the client closes the connection before authentication when the
router presents a host key that does not match the file, or an RSA host key
shorter than 3072 bits.

### Before the rollout

The router must present a host key of at least 3072 bits (RSA), or an ECDSA or
Ed25519 key. Check this on the node before you roll out the agent:

```bash
ssh-keyscan -p 830 169.254.33.1 2>/dev/null | ssh-keygen -lf -
```

The first column is the size of the key. If the router presents a shorter RSA
key, the agent does not connect. Keep this order:

1. Roll out the node image that gives the router a persistent host key and writes
   it to the `known_hosts` file.
2. Check the host key with the command above on every node.
3. Roll out the agent.

## SSH algorithms

The NETCONF client negotiates only these algorithms, in order of preference:

| Category | Algorithms |
|----------|------------|
| Key exchange | `mlkem768x25519-sha256`, `curve25519-sha256`, `ecdh-sha2-nistp521`, `ecdh-sha2-nistp384`, `ecdh-sha2-nistp256`, `diffie-hellman-group16-sha512` |
| MAC | `hmac-sha2-512-etm@openssh.com`, `hmac-sha2-256-etm@openssh.com`, `hmac-sha2-512`, `hmac-sha2-256` |
| Host key | `ssh-ed25519`, `ecdsa-sha2-nistp521`, `ecdsa-sha2-nistp384`, `ecdsa-sha2-nistp256`, `rsa-sha2-512`, `rsa-sha2-256` |

For each `CRA_URL` the client requests only the host key algorithms that match
the key types `known_hosts` holds for that endpoint (an `ssh-rsa` entry maps to
`rsa-sha2-512` and `rsa-sha2-256`). A router that also has an Ed25519 key
therefore still presents the pinned RSA key.

`mlkem768x25519-sha256` combines X25519 with the post-quantum method ML-KEM-768.
A router that does not offer it negotiates the next algorithm of the list.

Ciphers are the `golang.org/x/crypto/ssh` defaults (AES-GCM, ChaCha20-Poly1305,
AES-CTR). A router that offers none of the algorithms of one category fails the
handshake; the agent logs the negotiation error and does not send credentials.

## Opt-outs (not PSA-compliant)

Use these only for a router that cannot meet the settings above, and only until
the router is fixed. The agent logs a warning at start when one is active.

- `CRA_SSH_MIN_RSA_HOST_KEY_BITS=2048` accepts shorter RSA host keys.
- `CRA_SSH_LEGACY_ALGORITHMS=true` negotiates the `golang.org/x/crypto/ssh`
  default key exchanges, MACs and host key algorithms, which include
  `diffie-hellman-group14-sha1`.

Host key verification against `CRA_KNOWN_HOSTS` has no opt-out.
