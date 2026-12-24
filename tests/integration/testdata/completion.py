"""Drive Tab in an isolated interactive shell and inspect its menu and parsed arguments."""
import os
import pty
import re
import select
import signal
import sys
import time
from pathlib import Path

shell, binary = map(Path, sys.argv[1:])
Path("service").mkdir()
Path("build=local").mkdir()
Path("team docs").mkdir()
Path("team docs/env=local.yaml").touch()
Path("team docs/service config.yaml").touch()
Path("goairix.stack.yaml").write_text(
    "schemaVersion: 2\nname: shop\nservices:\n  catalog: {path: catalog}\n"
)
pid, fd = pty.fork()
if pid == 0:
    flags = ["-f", "-i"] if shell.name == "zsh" else ["--noprofile", "--norc", "-i"]
    os.execve(shell, [str(shell), *flags], dict(
        os.environ, HOME=os.getcwd(), PATH=str(binary.parent) + ":" + os.environ["PATH"],
        TERM="xterm", INPUTRC="/dev/null", LC_ALL="C", ZDOTDIR=os.getcwd(),
    ))


def send(data):
    os.write(fd, data.encode())


def wait_for(*patterns):
    output = b""
    deadline = time.monotonic() + 10
    while not all(re.search(pattern, re.sub(rb"\x1b\[[0-9;?]*[A-Za-z]", b"", output)) for pattern in patterns):
        timeout = deadline - time.monotonic()
        if timeout <= 0 or not select.select([fd], [], [], timeout)[0]:
            raise AssertionError(f"{shell.name}: expected {patterns!r}, saw {output!r}")
        output += os.read(fd, 65536)
    return output


def menu(line, candidates):
    send(line + "\t")
    wait_for(*(rb"\b" + word.encode() + rb"\b" for word in candidates))
    # Queue editor keystrokes after Tab. SIGINT can arrive while zsh still draws its menu.
    send("\x01\x0b")
    sync_prompt()


def completed(line, *expected):
    send(line + "\t")
    # Once completion returns, prepend printf to inspect argv without running the command.
    send("\x01printf '<%s>\\n' ")
    send("\r")
    # zsh removes its optional trailing slash when the editing cursor moves away.
    pattern = b"".join(b"<" + re.escape(word.rstrip("/").encode()) +
                       (b"/?" if word.endswith("/") else b"") + b">\r\n" for word in expected)
    wait_for(pattern)
    sync_prompt()


def sync_prompt():
    # Use a fresh marker since the shell can redraw its prompt in the same read as the result.
    send("printf '\\036done\\037'\r")
    wait_for(b"\x1edone\x1f")


try:
    if shell.name == "zsh":
        setup = "bindkey -e; autoload -Uz compinit; compinit -D; source <(goairix completion zsh)"
    else:
        setup = "set -u; set -o emacs; bind 'set show-all-if-ambiguous on'; eval \"$(goairix completion bash)\""
    send(setup + "; PS1='READY> '; printf '\\036ready\\037'\r")
    wait_for(b"\x1eready\x1f")
    menu("goairix ", ["add", "adopt", "build", "check", "completion", "dev", "doctor", "gen", "help", "module", "new", "proto", "skill", "stack", "upgrade", "version"])
    menu("goairix stack ", ["build", "check", "context", "dash", "deps", "down", "env", "gateway", "gen", "go", "help", "ide", "init", "link", "lint", "logs", "open", "proto", "restart", "routes", "service", "shell", "status", "sync", "test", "up", "upgrade", "web"])
    menu("goairix stack gateway ", ["add", "remove"])
    menu("goairix stack service ", ["add", "new", "remove"])
    menu("goairix completion ", ["bash", "powershell", "zsh"])
    menu("goairix --lang=zh stack service ", ["add", "new", "remove"])
    completed("goairix module ", "goairix", "module", "add")
    completed("goairix skill ", "goairix", "skill", "install")
    completed("goairix new demo --components=http,grpc-s", "goairix", "new", "demo", "--components=http,grpc-server")
    completed("goairix new demo -components=http,grpc-s", "goairix", "new", "demo", "-components=http,grpc-server")
    completed("goairix skill install --dir build=lo", "goairix", "skill", "install", "--dir", "build=local/")
    completed("goairix skill install --dir=build=lo", "goairix", "skill", "install", "--dir=build=local/")
    completed(r"goairix dev --config team\ docs/env=lo", "goairix", "dev", "--config", "team docs/env=local.yaml")
    completed("goairix stack logs cat", "goairix", "stack", "logs", "catalog")
    completed("goairix skill install --dir tea", "goairix", "skill", "install", "--dir", "team docs/")
    completed("goairix dev --config=team\\ docs/serv", "goairix", "dev", "--config=team docs/service config.yaml")
    completed('goairix dev --config "team docs/serv', "goairix", "dev", "--config", "team docs/service config.yaml")
    completed("goairix stack ser", "goairix", "stack", "service")
finally:
    os.kill(pid, signal.SIGKILL)
    os.close(fd)
    os.waitpid(pid, 0)
