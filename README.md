# npiperelay

`npiperelay` connects standard input and output to a local Windows named pipe.
It is primarily useful from the Windows Subsystem for Linux (WSL), where tools
such as `socat` can expose a Windows pipe as a Unix socket or pseudo-terminal.

```text
Linux client <-> Unix socket or PTY <-> socat <-> npiperelay.exe
                                                    <-> Windows named pipe
                                                    <-> Windows service
```

Typical uses include:

- forwarding the Windows OpenSSH agent into WSL;
- exposing a Windows service's named pipe as a Unix socket;
- connecting to a Hyper-V virtual machine's serial console; and
- attaching a debugger to a Hyper-V guest through a virtual COM port.

`npiperelay` is a Windows executable. It connects only to local pipe paths in
the `\\.\pipe\<name>` namespace; it does not create named pipes or listen on
TCP or Unix sockets itself.

## Requirements

- Windows with permission to open the target named pipe.
- WSL interoperability if the executable is launched from WSL.
- [`socat`](http://www.dest-unreach.org/socat/) for the Unix socket and PTY
  examples. On Debian and Ubuntu, install it with `sudo apt install socat`.
- Go 1.24 or newer only when building from source.

## Installation

Download an archive from [GitHub Releases](https://github.com/kiliant/npiperelay/releases)
or build the executable from source.

Keep `npiperelay.exe` on a Windows-mounted filesystem, such as `/mnt/c`, when
using it from WSL. This gives the Windows process a regular Windows path and
avoids filesystem-interoperability surprises.

### Build from WSL

The Go toolchain can cross-compile the executable directly:

```bash
git clone https://github.com/kiliant/npiperelay.git
cd npiperelay
GOOS=windows GOARCH=amd64 go build -o /mnt/c/Users/<windows-user>/bin/npiperelay.exe .
```

Use `GOARCH=386` or `GOARCH=arm64` for the other supported release
architectures.

Add the Windows directory to `PATH`, or link the executable from a directory
already in the WSL path:

```bash
sudo ln -s /mnt/c/Users/<windows-user>/bin/npiperelay.exe /usr/local/bin/npiperelay.exe
```

The `.exe` suffix is required when invoking a Windows executable from WSL; see
Microsoft's [WSL interoperability documentation](https://learn.microsoft.com/en-us/windows/dev-environment/wsl-interop)
for details.

### Build from Windows

From PowerShell or Command Prompt with Go installed:

```powershell
go build -o npiperelay.exe .
```

## Command-line usage

```text
npiperelay.exe [options] PIPE
```

`PIPE` may use forward slashes, which are easier to quote in a shell, or the
native Windows spelling:

```text
//./pipe/openssh-ssh-agent
\\.\pipe\openssh-ssh-agent
```

Remote named pipes are not supported.

| Option | Behavior |
| --- | --- |
| `-p` | Wait until a missing or busy pipe becomes available. |
| `-s` | Send a zero-length message after standard input reaches EOF. Some message-mode pipe protocols use this as an end-of-input marker. |
| `-ep` | Exit when pipe output reaches EOF instead of waiting for more standard input. |
| `-ei` | Exit when standard input reaches EOF instead of waiting for more pipe output. |
| `-v` | Log connection and relay lifecycle events to standard error. |

By default, the relay retries a busy pipe for up to two seconds and reports a
missing pipe immediately. With `-p`, it keeps retrying both until it connects or
is interrupted.

Without `-ep` or `-ei`, the relay preserves both directions independently and
waits until both have finished or the pipe closes. Press Ctrl-C to cancel a
foreground relay. Use `-v` first when diagnosing a connection problem.

## Example scripts

The [`scripts`](scripts) directory contains small `socat` wrappers. Install
them somewhere in the WSL path if you want to use the commands shown below:

```bash
sudo install -m 0755 scripts/* /usr/local/bin/
```

| Script | Purpose |
| --- | --- |
| `docker-relay` | Expose `//./pipe/docker_engine` as `/var/run/docker.sock`. |
| `mysqld-relay` | Expose `//./pipe/MYSQL` as `/var/run/mysqld/mysqld.sock`. |
| `serial-relay` | Reconnect a named pipe to a persistent PTY link. |
| `vmserial-connect` | Look up a Hyper-V VM's configured COM pipe and attach the terminal directly. |

Treat the scripts as examples: pipe names, socket paths, ownership, and exit
semantics depend on the service being relayed.

## Forward the Windows SSH agent into WSL

First ensure that the Windows `ssh-agent` service is running and that the keys
you need have been added to it. Then add the following to `.bashrc` or an
equivalent WSL shell startup file:

```bash
export SSH_AUTH_SOCK="$HOME/.ssh/agent.sock"
mkdir -p "$HOME/.ssh"

if ! pgrep -u "$(id -u)" -f 'socat.*openssh-ssh-agent' >/dev/null; then
    rm -f "$SSH_AUTH_SOCK"
    nohup socat \
        UNIX-LISTEN:"$SSH_AUTH_SOCK",fork,mode=600 \
        EXEC:"npiperelay.exe -ei -s //./pipe/openssh-ssh-agent",nofork \
        >"$HOME/.ssh/agent-relay.log" 2>&1 &
fi
```

Open a new WSL shell and confirm that the agent is reachable:

```bash
ssh-add -l
```

If the relay stopped but left a stale socket, remove
`$HOME/.ssh/agent.sock` and start it again. The socket is created with mode
`0600` so only its WSL owner can access the forwarded agent.

## Connect to a Windows service through a Unix socket

The general `socat` pattern is:

```bash
socat \
    UNIX-LISTEN:/tmp/service.sock,fork,unlink-early,mode=600 \
    EXEC:"npiperelay.exe -p -ep -s //./pipe/service",nofork
```

Choose the `npiperelay` EOF options required by the service's protocol. Also
choose deliberate Unix socket ownership and permissions: anyone who can open
the Unix socket gains the Windows access of the user running
`npiperelay.exe`.

### Docker Engine

For current Docker Desktop installations, Docker's
[built-in WSL 2 integration](https://docs.docker.com/desktop/features/wsl/)
is usually the simpler choice. The included `docker-relay` remains useful when
you specifically need to expose the Windows `docker_engine` pipe as a Unix
socket.

The script expects a `docker` group and must create `/var/run/docker.sock`:

```bash
sudo groupadd -f docker
sudo usermod -aG docker "$USER"
sudo docker-relay
```

Log out and back in after changing group membership, then test from another
shell with `docker info`. Membership in the `docker` group grants powerful
access to the Docker daemon; add only trusted users.

### MySQL Server

Configure MySQL Server on Windows to accept named-pipe connections before
starting the relay. The included script expects the default pipe name
`//./pipe/MYSQL`.

Run it through `sudo` in the foreground:

```bash
sudo mysqld-relay
```

On first use, the script creates `/var/run/mysqld`, creates the WSL `mysql`
group if necessary, and adds the invoking user to that group. Log out and back
in if it reports a group-membership change. Linux clients can then connect to
`/var/run/mysqld/mysqld.sock`.

## Connect to a Hyper-V serial port

Configure a Hyper-V VM's COM port from an elevated PowerShell session. For a
VM named `foo`, COM1, and a pipe named `foo_debug_pipe`:

```powershell
Set-VMComPort -VMName "foo" -Number 1 -Path "\\.\pipe\foo_debug_pipe"
```

See Microsoft's [`Set-VMComPort` reference](https://learn.microsoft.com/en-us/powershell/module/hyper-v/set-vmcomport)
for other configuration forms.

The guest must also be configured to use the corresponding serial device
(typically `/dev/ttyS0` for COM1) as a console or debug port.

### Attach the current terminal

`vmserial-connect` queries Hyper-V for the configured pipe and connects the
terminal in raw mode:

```bash
vmserial-connect foo 1
```

Press Ctrl-O to disconnect.

The Windows user running `npiperelay.exe` must have permission to manage the
VM, usually through the Hyper-V Administrators group or an elevated WSL
session.

### Create a PTY for screen or gdb

Use `serial-relay` when another Linux program needs a device-like path:

```bash
serial-relay //./pipe/foo_debug_pipe "$HOME/foo-pty" &
screen "$HOME/foo-pty"
```

For kernel debugging, connect GDB to the same PTY:

```gdb
file ./vmlinux
target remote /home/<wsl-user>/foo-pty
```

## Troubleshooting

- **`Access is denied`:** the Windows user running `npiperelay.exe` cannot
  open the pipe. Adjust the service's pipe permissions, add the user to the
  appropriate Windows group, or start WSL elevated when appropriate.
- **`The system cannot find the file specified`:** confirm the Windows service
  is running and the pipe name is correct. Add `-p` when the pipe may appear
  later.
- **The executable does not start from WSL:** include the `.exe` suffix, check
  that WSL interoperability is enabled, and try a path on a mounted Windows
  drive such as `/mnt/c`.
- **A Unix socket already exists:** stop any old relay process and remove the
  stale socket before restarting `socat`.
- **The relay remains open after one direction finishes:** select `-ep` or
  `-ei` according to which EOF should terminate the connection.
- **The pipe connects but the protocol stalls:** verify whether the server
  expects the zero-length message sent by `-s`; it is protocol-specific.

## Development

Platform-independent relay and path tests run on any supported Go host:

```bash
go test -race ./...
```

Vet and cross-compile the Windows command from Linux, macOS, or WSL:

```bash
GOOS=windows GOARCH=amd64 go vet ./...
GOOS=windows GOARCH=amd64 go build -o npiperelay.exe .
```

The Windows CI job also exercises named-pipe integration tests. When module
dependencies change, update both module metadata and the checked-in vendor
directory:

```bash
go mod tidy
go mod vendor
```

## License

`npiperelay` is available under the [MIT License](LICENSE).
