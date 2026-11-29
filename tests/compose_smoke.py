"""Build and test an isolated Compose installation, then remove its test volumes."""
import http.cookiejar
import json
import os
import secrets
import subprocess
import tempfile
import time
import urllib.error
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def run():
    subprocess.run(["docker", "info", "--format", "{{.ServerVersion}}"], cwd=ROOT, check=True)
    project = "bf-test-" + secrets.token_hex(8)
    with tempfile.TemporaryDirectory() as directory:
        override = Path(directory, "ports.yml")
        override.write_text('services:\n  brightflow:\n    ports: !override\n      - "127.0.0.1::8080"\n')
        base = ["docker", "compose", "-p", project, "-f", "docker-compose.yml", "-f", str(override)]
        env = {**os.environ, "BRIGHTFLOW_IMAGE": project + ":test", "BRIGHTFLOW_SECURE_COOKIE": "false"}

        def compose(*args, capture=False):
            return subprocess.run(base + list(args), cwd=ROOT, env=env, text=True,
                                  check=True, stdout=subprocess.PIPE if capture else None).stdout

        browser = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))

        def request(path, expected, data=None):
            req = urllib.request.Request(origin + path, headers={"Content-Type": "application/json"},
                                         data=None if data is None else json.dumps(data).encode())
            try:
                response = browser.open(req, timeout=5)
            except urllib.error.HTTPError as error:
                response = error
            with response:
                if response.status != expected:
                    raise RuntimeError(f"{path} returned {response.status}, expected {expected}")
                return response.read()

        try:
            compose("up", "--build", "-d", "--wait", "--wait-timeout", "120")
            origin = "http://" + compose("port", "brightflow", "8080", capture=True).strip()
            assert b"/assets/" in request("/", 200)
            login = {"email": "admin@example.test", "password": secrets.token_urlsafe(32)}
            request("/api/v1/auth/login", 401, login)
            # Accounts are created by sign-up or, for internal accounts, by the CLI.
            subprocess.run(base + ["exec", "-T", "-e", "BRIGHTFLOW_NEW_EMAIL=" + login["email"],
                                   "-e", "BRIGHTFLOW_NEW_WORKSPACE=Compose test", "brightflow",
                                   "/brightflow", "create-account"],
                           cwd=ROOT, env=env, text=True, check=True, input=login["password"] + "\n")
            request("/api/v1/auth/login", 204, login)
            before = json.loads(request("/api/v1/auth/me", 200))
            assert before["role"] == "Administrator"

            compose("restart")
            for attempt in range(60):
                try:
                    # The ephemeral host port can change on restart.
                    origin = "http://" + compose("port", "brightflow", "8080", capture=True).strip()
                    request("/readyz", 200)
                    break
                except (OSError, ValueError, RuntimeError, subprocess.CalledProcessError):
                    if attempt == 59:
                        raise
                    time.sleep(1)
            assert json.loads(request("/api/v1/auth/me", 200)) == before
            request("/api/v1/auth/logout", 204, {})
            request("/api/v1/auth/me", 401)
            request("/api/v1/auth/login", 204, login)
            assert json.loads(request("/api/v1/auth/me", 200)) == before
            print("Compose account creation, authentication and restart persistence passed.")
        finally:
            compose("down", "--volumes", "--rmi", "local")


if __name__ == "__main__":
    run()
