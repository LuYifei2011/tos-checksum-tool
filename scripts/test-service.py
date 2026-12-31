#!/usr/bin/env python3
"""Exercise the packaged service only on an isolated GitHub Actions Linux runner."""
import argparse
import grp
import http.client
import os
from pathlib import Path
import pwd
import shutil
import socket
import subprocess
import sys
import time
from metadata import load


def run(*args, check=True):
    result = subprocess.run(args, text=True, capture_output=True)
    if check and result.returncode:
        raise RuntimeError(f"{' '.join(args)} failed ({result.returncode})\n{result.stdout}{result.stderr}")
    return result


def wait_state(unit, expected):
    for _ in range(100):
        state = run("systemctl", "is-active", unit, check=False).stdout.strip()
        if state == expected:
            return
        time.sleep(0.1)
    raise AssertionError(f"service state is {state}, expected {expected}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("package", type=Path)
    args = parser.parse_args()
    if sys.platform != "linux" or os.geteuid() != 0 or os.environ.get("GITHUB_ACTIONS") != "true":
        parser.exit(1, "Run only as root on an isolated GitHub Actions Linux runner\n")
    app_id = load()["id"]
    app = Path("/usr/local") / app_id
    service, sock_unit = app_id + ".service", app_id + ".socket"
    socket_path = Path("/var/api") / (app_id + ".sock")
    if app.exists() or app.is_symlink() or socket_path.exists() or socket_path.is_symlink() or run("id", app_id, check=False).returncode == 0:
        parser.exit(1, "Refusing to replace an existing application or account\n")
    package = str(args.package.resolve())
    created_account = False
    created_group = False
    primary_group = app_id + "-runtime"
    for name in (app_id, primary_group):
        if run("getent", "group", name, check=False).returncode == 0:
            parser.exit(1, f"Refusing to replace existing group {name}\n")
    try:
        run("dpkg", "--install", package)
        assert not (app / "data").exists()
        assert (app / "webui/index.html").is_file()
        # postinst must provision the group before the platform creates its user.
        installed_gid = grp.getgrnam(app_id).gr_gid
        assert installed_gid > 0
        assert run("id", app_id, check=False).returncode != 0
        # Match TOS accounts whose primary group differs from the dedicated group.
        run("groupadd", "--system", primary_group)
        created_group = True
        run("useradd", "--system", "--no-user-group", "--gid", primary_group, "--no-create-home", "--shell", "/usr/sbin/nologin", app_id)
        created_account = True
        account = pwd.getpwnam(app_id)
        assert account.pw_gid == grp.getgrnam(primary_group).gr_gid
        assert grp.getgrnam(app_id).gr_gid == installed_gid
        run("systemctl", "reset-failed", service, sock_unit)
        run("systemctl", "start", service)
        wait_state(service, "active")
        connection = http.client.HTTPConnection("localhost", timeout=5)
        connection.sock = socket.socket(socket.AF_UNIX)
        connection.sock.settimeout(5)
        connection.sock.connect(str(socket_path))
        connection.request("GET", "/api/info")
        response = connection.getresponse()
        assert response.status == 401, "socket must enforce authentication"
        response.read()
        connection.close()
        static = http.client.HTTPConnection("localhost", timeout=5)
        static.sock = socket.socket(socket.AF_UNIX)
        static.sock.settimeout(5)
        static.sock.connect(str(socket_path))
        static.request("GET", "/")
        page = static.getresponse()
        assert page.status == 404
        assert (app / "webui/index.html").read_bytes() not in page.read()
        static.close()
        data = app / "data"
        assert not data.exists(), "checksum service must work without persistent data"
        pid = int(run("systemctl", "show", "--property=MainPID", "--value", service).stdout)
        assert Path(f"/proc/{pid}").stat().st_uid == account.pw_uid
        dedicated_gid = grp.getgrnam(app_id).gr_gid
        assert dedicated_gid == installed_gid and dedicated_gid != account.pw_gid
        assert Path(f"/proc/{pid}").stat().st_gid == dedicated_gid
        assert socket_path.stat().st_uid == account.pw_uid
        assert socket_path.stat().st_gid == dedicated_gid
        assert socket_path.stat().st_mode & 0o777 == 0o660
        # Emulate data retained from an older installation.
        data.mkdir(mode=0o700)
        record = data / "retain.txt"
        record.write_text("user data")
        run("systemctl", "stop", service)
        assert not socket_path.exists()
        run("systemctl", "start", service)
        wait_state(service, "active")
        (app / "webui").mkdir(exist_ok=True)
        (app / "webui" / "index.html").write_text("old frontend")
        (app / "webui" / "stale.js").write_text("old resource")
        run("dpkg", "--install", package)
        wait_state(service, "active")
        assert grp.getgrnam(app_id).gr_gid == installed_gid
        assert not (app / "webui/stale.js").exists()
        assert (app / "webui/index.html").read_text() != "old frontend"
        assert record.read_text() == "user data"
        run("dpkg", "--remove", app_id)
        for directory in (Path("/etc/systemd/system"), Path("/etc/systemd/system/sockets.target.wants")):
            link = directory / sock_unit
            assert not link.is_symlink(), f"Socket symlink left after removal: {link}"
        run("dpkg", "--purge", app_id)
        assert not (app / "webui").exists() and not socket_path.exists()
        assert record.read_text() == "user data"
        assert run("systemctl", "is-enabled", service, check=False).returncode != 0
        assert run("systemctl", "is-enabled", sock_unit, check=False).returncode != 0
        print("PASS systemd: install-time group provisioning, delayed account, dedicated GID, non-root HTTP, socket ownership, stateless startup, restart, upgrade, removal")
    except Exception:
        print(run("journalctl", "-u", service, "-n", "80", "--no-pager", check=False).stdout, file=sys.stderr)
        raise
    finally:
        run("systemctl", "stop", service, sock_unit, check=False)
        run("dpkg", "--purge", app_id, check=False)
        if created_account:
            run("userdel", app_id, check=False)
        if created_group:
            run("groupdel", primary_group, check=False)
        # The application group is deliberately retained on uninstall for existing data.
        run("groupdel", app_id, check=False)
        if app.is_dir() and not app.is_symlink():
            shutil.rmtree(app)


if __name__ == "__main__":
    main()
