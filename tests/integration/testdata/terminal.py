"""Exercise the installed command through a pseudo-terminal, including its exit status."""
import fcntl
import os
import pty
import select
import signal
import subprocess
import sys
import termios
import time
from pathlib import Path


def run(args, steps, expected_code, redirect=False):
    master, slave = pty.openpty()
    original = termios.tcgetattr(slave)
    try:
        with subprocess.Popen(
            [sys.argv[1], *args], stdin=slave, stderr=slave,
            stdout=subprocess.PIPE if redirect else slave,
        ) as proc:
            pending = b""
            try:
                for prompt, keys in steps:
                    deadline = time.monotonic() + 5
                    while prompt not in pending:
                        timeout = max(0, deadline - time.monotonic())
                        if not select.select([master], [], [], timeout)[0]:
                            raise AssertionError(f"missing prompt {prompt!r}: {pending!r}")
                        pending += os.read(master, 65536)
                    pending = pending.split(prompt, 1)[1]
                    if keys == signal.SIGINT:
                        proc.send_signal(keys)
                    else:
                        os.write(master, keys)
                output, _ = proc.communicate(timeout=5)
            finally:
                if proc.poll() is None:
                    proc.kill()
            assert proc.returncode == expected_code, (args, proc.returncode)
            restored = termios.tcgetattr(slave)
            # Darwin sets PENDIN itself when canonical input resumes.
            restored[3] &= ~termios.PENDIN
            original[3] &= ~termios.PENDIN
            assert restored == original, "terminal mode was not restored"
            return output
    finally:
        os.close(master)
        os.close(slave)


# BS and DEL erase whole characters. Pasted answers can span multiple prompts.
output = run(["new", "demo", "--dry-run"], [
    (b"Go module: ", "example.org/demo错".encode() + b"\x08X\x7f\rhttp\r"),
], 0, redirect=True)
assert b"Module: example.org/demo\n" in output and b"\x1b" not in output

output = run(["new", "demo", "--lang=zh", "--dry-run"], [
    ("Go 模块路径：".encode(), "example.org/demo错".encode() + b"\x7f\rhttp\r"),
], 0, redirect=True)
assert "Go 模块：example.org/demo\n".encode() in output
run(["--lang=zh", "stack", "init", "demo"], [
    ("HTTP 网关".encode(), b"\r"),
    ("启用 gRPC 服务发现".encode(), "是\r".encode()),
    ("后端名称".encode(), b"\x03"),
], 130)

run(["stack", "init", "demo"], [
    (b"[none]: ", b"\r"),
    (b"Enable gRPC discovery?", b"yes\r"),
    (b"[shared]: ", b"\r"),
    (b"etcd source", b"manag\x03"),
], 130)
manifest = Path("goairix.stack.yaml")
manifest.write_text("schemaVersion: 1\nname: shop\n")
run(["stack", "service", "new", "demo"], [(b"Go module", b"\x03")], 130)
manifest.unlink()
run(["new", "demo"], [(b"Go module: ", signal.SIGINT)], 130)
assert not list(Path.cwd().iterdir()), "a cancelled command wrote to the project directory"

# Both commands must report progress even while another invocation holds the stack lock.
commands = [
    (["stack", "up"], b"Preparing stack deployment"),
    (["stack", "down", "--lang=zh"], "正在准备停止 stack".encode()),
]
lock = os.open(".", os.O_RDONLY)
try:
    fcntl.flock(lock, fcntl.LOCK_EX)
    for args, banner in commands:
        run(args, [(banner, signal.SIGINT)], 130)
finally:
    os.close(lock)

for args, _ in commands:
    assert run(args, [], 1, redirect=True) == b"", args
