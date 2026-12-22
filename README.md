# ncCmdExe


<img src="./assets/logo.png" alt="Logo" width="400"/>


---

### 🛠 NetCat with Command Execution!

A modern, powerful tool for network interaction and debugging, written in Go — packed with advanced features like command execution, port scanning, shell access, and more, all in a beautifully designed terminal UI.

---

## ✨ Features

-  **Listen and Connect**
-  **Command Execution**
-  **Interactive Shell Mode**
-  **Port Scanning with Version Detection**
-  **Guided terminal interface with one-paste invite codes**
-  **UDP / TCP Protocol Switching**
-  **Verbose & Keep-Alive Options**

---

## 🎬 See it in action

Device A shares its terminal and gets an invite code. Device B pastes the code
and has a shell on Device A. Address, password, encryption and identity check are all
in the code.

![Device A shares its terminal, Device B joins with the invite code](./assets/demo-share.gif)

| Start: three choices | Share: secure by default | Scan: open ports |
|---|---|---|
| ![Start screen: share, connect or scan](./assets/home.png) | ![Review screen: encrypted and password protected](./assets/share.png) | ![Scan results listing four open ports](./assets/scan.png) |

Run `./ncCmdExe` with no flags to get this interface. Details are
[further down](#no-flags--guided-interface).

## 📦 Installation

### 🔹 Prebuilt binaries

Download the file for your system from the
[Releases page](https://github.com/prem0x01/ncCmdExe/releases) (Linux and macOS
on amd64/arm64, Windows amd64), check it against `SHA256SUMS`, and run it:

```bash
sha256sum -c --ignore-missing SHA256SUMS
chmod +x ncCmdExe-linux-amd64 && ./ncCmdExe-linux-amd64 --version
```

Releases are built by CI when a `v*` tag is pushed (`git tag v0.1.0 && git push origin v0.1.0`).

> **Building from source** — make sure [Go](https://golang.org/dl/) is installed on your system (Go 1.25+ required, see `go.mod`)

### 🔹 Option 1: Run directly (for development)

```bash
git clone https://github.com/prem0x01/ncCmdExe.git
cd ncCmdExe
go run main.go [flags/arguments]
```

### 🔹 Option 2: Build a binary

`make build` builds with the version stamped in; `make dist` cross-compiles
Linux, macOS and Windows binaries into `./dist`; `make check` runs what CI runs.
Or by hand:

```bash
go build -o ncCmdExe .
./ncCmdExe [flags/arguments]
```

---

## 🚀 Usage examples

Every example below uses two terminals: one for the listener (`-l`), one for the connecting client. Swap `127.0.0.1` for a real host/IP when testing across machines.

### Plain relay (classic netcat)

```bash
# terminal 1 — listen
./ncCmdExe -l 4444

# terminal 2 — connect
./ncCmdExe 127.0.0.1 4444
```
Anything typed on one side is streamed to the other. Good for quick data transfer or debugging raw TCP.

It works in pipes and scripts too. Only the other side's data goes to stdout;
messages go to stderr, and a failed connection exits with code 1.

```bash
./ncCmdExe -l 4444 > backup.tar                 # receive a file
./ncCmdExe -N 10.0.0.5 4444 < backup.tar        # send it (-N: exit as soon as it is sent)
printf 'GET / HTTP/1.0\r\n\r\n' | ./ncCmdExe example.com 80
```

A plain listener handles one connection and exits, like `nc`. Use `--keep-open`
to keep accepting.

More of what `nc` does:

```bash
./ncCmdExe -u -l 5000                         # UDP: talk to the first sender, both ways
./ncCmdExe -u -l 5000 --keep-open             # UDP: receive from everyone, no replies
./ncCmdExe -w 10 HOST 4444                    # give up after 10 s without traffic
./ncCmdExe -6 HOST 4444                       # IPv6 only (-4: IPv4 only)
./ncCmdExe -l -U /tmp/chat.sock               # Unix socket instead of a port
./ncCmdExe -x 127.0.0.1:9050 HOST 80          # through a SOCKS5 proxy, e.g. Tor
./ncCmdExe -X connect -x proxy:3128 HOST 443  # through an HTTP proxy
```

The proxy looks up the host name, not your computer. Proxies that need a login
are not supported.

Coming from `nc`, these differ:

| `nc` | Here |
|---|---|
| `-k` keep listening | `--keep-open` (`-k` is TCP keep-alive) |
| `-v` verbose | on by default, on stderr (`-v` prints the version) |
| `-s` source address | not available (`-s` serves a shell) |
| `-N` shut down after EOF | same; without it, after the other side has been quiet for 2 seconds |
| `-X 4` (SOCKS4), `-P` (proxy login), `-n` | not available |

### Interactive exec REPL (`--exec-mode`)

Run commands remotely with output streamed back, `cd` support, and file transfer built in — but no PTY, so avoid programs that talk directly to a terminal (`sudo`, `vim`, `ssh` password prompts).

```bash
# terminal 1 — server
./ncCmdExe -l -p 4444 --exec-mode

# terminal 2 — client
./ncCmdExe 127.0.0.1 -p 4444 --exec-mode
```
```
~ $ ls
~ $ !upload ./notes.txt      # send a file to the server
~ $ !download report.csv     # pull a file from the server
~ $ exit
```

The REPL prompt supports cursor keys, Up/Down command history and Tab
completion of `!` commands and local paths after `!upload`. Piped input
(`echo ls | ncCmdExe ...`) still works as plain lines.

### Full remote shell with PTY (`--tty`)

A real interactive shell over the wire — arrow keys, tab-completion, `sudo` password prompts, and your shell's own prompt/theme all work correctly.

```bash
# terminal 1 — server
./ncCmdExe -l -p 4444 --tty

# terminal 2 — client
./ncCmdExe 127.0.0.1 -p 4444 --tty
```
Press `Ctrl+]` to detach without closing the server.

### PTY bind shell (`-s`)

Same PTY experience as `--tty`, but launched from the listener side (`-l -s`) instead of a dedicated shell-handshake mode:

```bash
./ncCmdExe -l -p 4444 -s
```

### Classic `-e` (run one fixed command on connect)

```bash
./ncCmdExe -l -p 4444 -e "whoami"
```

### Port scanning

```bash
./ncCmdExe -S 192.168.1.1 --ports 1-1024 --verbose
./ncCmdExe -S 192.168.1.1 --ports 1-1024 --json --workers 200   # JSON on stdout
./ncCmdExe -S 192.168.1.1 --ports 22,80,443 -V                  # service version detection
```

```bash
./ncCmdExe -z 192.168.1.1 -p 22          # like nc -z: prints "host 22 open", exit 0 if open, 1 if not
./ncCmdExe -z 192.168.1.1 --ports 20-100  # list the open ports in a range
```

Ports are reported `open`, `closed` (actively refused) or `filtered` (timed out),
each with the measured round-trip time. `--version` prints the build
version; service version detection moved from `-v` to `-V` / `--version-scan`.

UDP works too, with `-u`:

```bash
./ncCmdExe -S -u 192.168.1.1                       # common UDP ports
./ncCmdExe -z -u 192.168.1.1 53                    # exit 0 only if it answers
```

A UDP service that dislikes the question stays silent, exactly like a firewall
does. Those ports are listed as "no reply" (`open|filtered` in JSON) rather than
guessed. Long UDP ranges are unreliable, because most systems report closed ports
only about once a second.

### Port forwarding (`-L`)

```bash
./ncCmdExe -L 8080:example.com:80            # localhost:8080 -> example.com:80
./ncCmdExe -L 0.0.0.0:2222:10.0.0.5:22       # expose a forward on all interfaces
```
Binds loopback unless you give a bind address or `--bind`. `--max-conns` caps
concurrent connections and `--verbose` logs each one. Forwarding is plain TCP.

### File transfers
`!upload` and `!download` in the exec REPL show a progress meter on a terminal
and verify a SHA-256 of the file end to end. A corrupted transfer is rejected
and the partial file removed.

### Reconnecting client

```bash
./ncCmdExe HOST -p 4444 --retry 5     # retry a failed connect: 1s, 2s, 4s, ... (max 30s)
```

### Screen streaming

```bash
# terminal 1 — server (captures + sends the screen)
./ncCmdExe -l -p 4444 --stream

# terminal 2 — client (opens a browser viewer)
./ncCmdExe 127.0.0.1 -p 4444 --stream
```

Frames are capped at 15 per second and JPEG quality 60. To save bandwidth, lower
them or shrink the picture:

```bash
./ncCmdExe -l -p 4444 --stream --fps 8 --quality 40 --scale 50
```

On a **Wayland** desktop the server captures through the screen-sharing portal
and GStreamer (`gst-launch-1.0` with the PipeWire plugin), so it is silent: no
shutter sound, no flash. GNOME asks you once per
start to approve sharing a screen. If those pieces are missing, `--stream`
stops with an explanation rather than taking noisy screenshots; pass
`--stream-fallback` to accept them anyway. X11, Windows and macOS are unchanged.

To approve only once, add `--remember-screen` and, if the desktop's dialog offers
it, choose to remember the selection. It requires `--psk`, because later viewers
are let in without asking you. To be asked again, delete
`~/.config/ncCmdExe/screen-approval`.

### No flags — guided interface

```bash
./ncCmdExe
```
Asks one small question at a time: share this computer, connect to one, or scan.

- **Share** picks a port, a password and encryption for you, then prints an
  invite code. You can change any of them before starting.
- **Connect** takes that code and has nothing else to ask. The code carries the
  address, the password and the certificate fingerprint, so the other computer's
  identity is checked too. You can also type an address, or run
  `./ncCmdExe HOST:PORT`.

An invite code works for anyone who has it while sharing is on: send it
privately. Set `NCCMDEXE_NO_ANIM=1` to turn the animations off.

---

## 🔒 Security

`ncCmdExe` can hand a remote peer a shell. Treat the options below as required,
not optional, whenever the listener is reachable by anyone you do not trust.

With `--psk`, an address that fails the password 5 times within 5 minutes is refused for the next 5 minutes. A wrong guess also costs one second.

| Flag | Effect |
|------|--------|
| `--bind ADDR` | Listen address. `-e`, `-s`, `--exec-mode` and `--tty` default to `127.0.0.1`; pass `--bind 0.0.0.0` to accept remote connections. Other modes default to all interfaces. (The TUI keeps listening on all interfaces.) |
| `--tls` | TLS 1.2+. The server uses an ephemeral self-signed certificate unless `--cert`/`--key` are given, and prints its SHA-256 fingerprint. |
| `--pin FP` | Client: only accept a server certificate with this fingerprint. Without it a TLS client is encrypted but open to a man-in-the-middle. |
| `--psk SECRET` | Both sides must know the secret (or set `NCCMDEXE_PSK`, which keeps it out of the process list). Checked with an HMAC-SHA256 challenge before any mode starts. |
| `--max-file-size N` | Largest file accepted from a peer (default `1G`, `0` = unlimited). Files that exceed it, or do not fit on the destination disk, are rejected. |
| `--max-conns N` | Cap on simultaneous connections. |
| `--once` | Exit after the first peer that passes the TLS/PSK handshake (TCP only). |

```bash
# encrypted, authenticated bind shell
./ncCmdExe -l -s --bind 0.0.0.0 --tls --psk "$SECRET" --once      # prints the fingerprint
./ncCmdExe HOST --tls --pin <fingerprint> --psk "$SECRET"
```

Things to know:

- File names sent by a peer are reduced to their last path element, and a transfer
  never writes more bytes than its header declared.
- A connected client can still download any file the server user can read
  (`!download <path>`) in `--exec-mode`. Only connect to servers you trust, and only
  let trusted clients connect to yours.
- `--udp` supports plain relay (datagrams are written to stdout as they arrive) and `-e` (one command run per
  datagram). Shell, exec-mode, tty and stream need TCP, and `--tls`/`--psk` are TCP only.
  There is no authentication on UDP.
- Wire format: frames are `type(1) | length(4, big-endian) | payload`. Control
  frames are limited to 1 MiB, screen frames to 16 MiB. See `internal/protocol/packet.go`.

## 🐳 Testing with Docker

You don't need a second physical machine to test `ncCmdExe` — two containers on a Docker bridge network behave like two real hosts on a LAN, with proper IP-to-IP routing, and are disposable if you're testing risky modes (`--exec-mode`, `--tty`, `-e`).

**1. Build a test image:**

```dockerfile
# Dockerfile.nctest
FROM golang:1.25-bookworm AS build
WORKDIR /src
COPY . .
RUN go build -o /ncCmdExe .

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends \
    sudo procps iproute2 iputils-ping vim less \
    && rm -rf /var/lib/apt/lists/*
RUN useradd -m -s /bin/bash tester && echo "tester ALL=(ALL) PASSWD:ALL" >> /etc/sudoers \
    && echo "tester:tester" | chpasswd
COPY --from=build /ncCmdExe /usr/local/bin/ncCmdExe
USER tester
WORKDIR /home/tester
ENTRYPOINT ["sleep", "infinity"]
```

```bash
docker build -f Dockerfile.nctest -t nccmdexe-test .
```

**2. Create a bridge network and start two containers on it:**

```bash
docker network create nctest
docker run -d --rm --network nctest --name nc-server nccmdexe-test
docker run -d --rm --network nctest --name nc-client nccmdexe-test

# find the server's IP
docker network inspect nctest -f '{{range .Containers}}{{.Name}} -> {{.IPv4Address}}{{"\n"}}{{end}}'
```

**3. Start the listener inside `nc-server`, then connect from `nc-client`:**

```bash
docker exec -d nc-server ncCmdExe -l -p 4444 --exec-mode
docker exec -it nc-client ncCmdExe 172.23.0.2 -p 4444 --exec-mode   # use the IP printed above
```

**4. Clean up:**

```bash
docker rm -f nc-server nc-client
docker network rm nctest
```

### Why the containers need to be on the same network

`ncCmdExe` just opens a TCP socket — it needs a routable path from client to server, nothing more. Containers on the same Docker bridge network get directly routable IPs, so this "just works." Put them on two separate isolated networks (or two different physical LANs / a home network vs. the internet) and a plain connection will time out — there's no route, the same way it would fail for `nc`, `ssh`, or any other raw TCP tool.

To reach a listener across network boundaries for real, you need one of:
- **Port forwarding** on the server side's router/firewall (`-p hostPort:containerPort` in Docker, or a router NAT rule for a home network)
- **A public listener**, e.g. a cloud VM with a real public IP
- **A tunnel**, e.g. `ngrok`, Tailscale/WireGuard, or an SSH reverse tunnel

Example of bridging two isolated Docker networks via a host port-forward:

```bash
docker network create nctest2
docker run -d --rm --network nctest -p 14444:4444 --name nc-server nccmdexe-test
docker run -d --rm --network nctest2 --name nc-client nccmdexe-test

docker exec -d nc-server ncCmdExe -l -p 4444 --exec-mode

# nc-client is on a different network — reach the server via the host gateway + published port
HOST_IP=$(docker network inspect nctest2 -f '{{(index .IPAM.Config 0).Gateway}}')
docker exec -it nc-client ncCmdExe $HOST_IP -p 14444 --exec-mode
```

> ⚠️ Because `--exec-mode`/`--tty`/`-e` give the connecting side command execution, only expose a listener beyond your local machine/network intentionally, and never to the open internet without authentication in front of it.

