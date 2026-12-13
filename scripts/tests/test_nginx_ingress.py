import base64
from contextlib import closing
import hashlib
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import socket
import ssl
import subprocess
import sys
import tempfile
import threading
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import acme_nginx


ROOT = Path(__file__).resolve().parents[2]
NGINX = os.environ.get("BRIDGE_TEST_NGINX")
DOMAINS = {
    "BRIDGE_DOMAIN": "bridge.example.test",
    "BRIDGE_WEB_DOMAIN": "web.example.test",
    "BRIDGE_ADMIN_DOMAIN": "admin.example.test",
    "PERSONAL_SITE_DOMAIN": "www.example.test",
    "PERSONAL_SITE_APEX": "example.test",
}


def run(*args):
    return subprocess.run(args, check=True, capture_output=True, text=True, timeout=15)


def free_port():
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()[1]


class Backend(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *_):
        pass

    def do_GET(self):
        if self.path == "/echo-wss":
            key = self.headers["Sec-WebSocket-Key"] + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
            self.send_response(101)
            self.send_header("Connection", "Upgrade")
            self.send_header("Upgrade", "websocket")
            self.send_header("Sec-WebSocket-Accept", base64.b64encode(hashlib.sha1(key.encode()).digest()).decode())
            self.end_headers()
            self.wfile.write(b"\x81\x06before")
            self.server.continue_stream.wait(15)
            self.wfile.write(b"\x81\x05after")
            self.close_connection = True
        elif self.path == "/events":
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Content-Length", "28")
            self.end_headers()
            self.wfile.write(b"data: before\n\n")
            self.server.continue_stream.wait(15)
            self.wfile.write(b"data: after!\n\n")
        else:
            self.reply(dict(self.headers))

    def do_POST(self):
        size = len(self.rfile.read(int(self.headers["Content-Length"])))
        self.reply({"size": size})
        self.close_connection = True

    def reply(self, value):
        body = json.dumps(value).encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


@unittest.skipUnless(NGINX, "set BRIDGE_TEST_NGINX to a local Nginx 1.27.3+ binary")
class NginxIngressTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix="bridge-nginx-")
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name).resolve()
        self.tls = self.root / "tls"
        self.incoming = self.tls / "incoming"
        self.incoming.mkdir(parents=True)
        self.ca = self.root / "ca.pem"
        run("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "90",
            "-subj", "/CN=Bridge Test Root", "-addext", "keyUsage=critical,keyCertSign,cRLSign",
            "-addext", "subjectKeyIdentifier=hash", "-keyout", str(self.root / "ca.key"), "-out", str(self.ca))
        self.csr("intermediate", "/CN=Bridge Test Intermediate")
        constraint = self.root / "intermediate.ext"
        constraint.write_text("basicConstraints=critical,CA:TRUE,pathlen:0\nkeyUsage=critical,keyCertSign,cRLSign\n"
                              "subjectKeyIdentifier=hash\nauthorityKeyIdentifier=keyid:always\n")
        self.intermediate = self.root / "intermediate.pem"
        self.sign("intermediate", self.ca, constraint, self.intermediate, 60)
        self.http_port, self.https_port = free_port(), free_port()
        self.site = self.root / "site"
        self.site.mkdir()
        self.site.joinpath("index.html").write_text("Development journal\n")
        self.acme = self.root / "acme"
        self.acme.mkdir()
        token_path = self.root / "challenge/.well-known/acme-challenge"
        token_path.mkdir(parents=True)
        token_path.joinpath("token-valid_123").write_bytes(b"challenge-token")
        self.backend = ThreadingHTTPServer(("127.0.0.1", 0), Backend)
        self.backend.continue_stream = threading.Event()
        self.addCleanup(self.backend.server_close)
        threading.Thread(target=self.backend.serve_forever, daemon=True).start()
        self.addCleanup(self.backend.shutdown)
        self.log = self.root / "error.log"
        self.config = self.root / "nginx.conf"
        self.nginx_args = (NGINX, "-p", str(self.root), "-e", str(self.log), "-c", str(self.config))

    def csr(self, name, subject):
        run("openssl", "req", "-new", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1", "-nodes",
            "-subj", subject, "-keyout", str(self.root / f"{name}.key"), "-out", str(self.root / f"{name}.csr"))

    def sign(self, name, issuer, extension, output, days):
        run("openssl", "x509", "-req", "-in", str(self.root / f"{name}.csr"), "-CA", str(issuer),
            "-CAkey", str(issuer.with_suffix(".key")), "-CAcreateserial", "-days", str(days),
            "-extfile", str(extension), "-out", str(output))

    def issue_fixture(self, names, *, days=45, fullchain=True):
        primary = next(iter(names))
        self.csr("leaf", f"/CN={primary}")
        extension = self.root / "leaf.ext"
        extension.write_text("extendedKeyUsage=serverAuth\nauthorityKeyIdentifier=keyid:always\nsubjectAltName="
                             + ",".join(f"DNS:{name}" for name in names) + "\n")
        chain = self.incoming / acme_nginx.CERT
        self.sign("leaf", self.intermediate, extension, chain, days)
        if fullchain:
            with chain.open("ab") as output:
                output.write(self.intermediate.read_bytes())
        self.incoming.joinpath(acme_nginx.KEY).write_bytes(self.root.joinpath("leaf.key").read_bytes())
        return acme_nginx.fingerprint(chain)

    def deployment(self, names, **options):
        return acme_nginx.Deployment(self.tls, tuple((name, self.https_port) for name in names), (),
                                     probe_address="127.0.0.1", ca_file=str(self.ca), **options)

    def render(self, *templates):
        self.listen_port = self.http_port if templates == ("acme-http",) else self.https_port
        nginx = ROOT / "deploy/nginx"
        snippets = self.root / "snippets"
        snippets.mkdir(exist_ok=True)
        for item in nginx.joinpath("snippets").glob("*.conf"):
            content = item.read_text().replace("/etc/nginx/tls", str(self.tls))
            content = content.replace('/dev/stdout', str(self.root / 'access.jsonl'))
            content = content.replace("listen 443", f"listen 127.0.0.1:{self.https_port}")
            content = content.replace("    resolver 127.0.0.11 valid=5s ipv6=off;\n", "")
            content = content.replace("server server:8080 resolve;", f"server 127.0.0.1:{self.backend.server_port};")
            snippets.joinpath(item.name).write_text(content)
        config = f"pid {self.root}/nginx.pid;\nerror_log {self.log};\nevents {{}}\nhttp {{\naccess_log off;\n"
        config += f'include {snippets}/access-log.conf;\n'
        for directive in ("client_body", "proxy", "fastcgi", "uwsgi", "scgi"):
            config += f"{directive}_temp_path {self.root}/{directive}_temp;\n"
        for template in templates:
            rendered = nginx.joinpath(f"{template}.conf.template").read_text()
            for key, value in DOMAINS.items():
                rendered = rendered.replace("${" + key + "}", value)
            rendered = rendered.replace("/etc/nginx/bridge", str(snippets)).replace("/srv/personal-log", str(self.site))
            rendered = rendered.replace("/srv/acme", str(self.root / "challenge"))
            rendered = rendered.replace('/dev/stdout', str(self.root / 'access.jsonl'))
            rendered = rendered.replace("listen 80", f"listen 127.0.0.1:{self.http_port}")
            rendered = rendered.replace("listen 443", f"listen 127.0.0.1:{self.https_port}")
            config += rendered
        self.config.write_text(config + "}\n")

    def nginx(self, _deployment, *args):
        try:
            return run(*self.nginx_args, *args)
        except subprocess.CalledProcessError as exc:
            exc.add_note(exc.stderr)
            raise

    def start(self):
        self.nginx(None, "-t")
        process = subprocess.Popen([*self.nginx_args, "-g", "daemon off;"])
        self.addCleanup(self.stop, process)
        for _ in range(100):
            if process.poll() is not None:
                self.fail(self.log.read_text())
            if self.root.joinpath("nginx.pid").exists():
                with socket.socket() as probe:
                    if probe.connect_ex(("127.0.0.1", self.listen_port)) == 0:
                        return process
            threading.Event().wait(0.05)
        self.fail("Nginx did not start")

    @staticmethod
    def stop(process):
        if process.poll() is None:
            process.terminate()
            process.wait(timeout=10)

    def connect(self, name):
        context = ssl.create_default_context(cafile=str(self.ca))
        raw = socket.create_connection(("127.0.0.1", self.https_port), timeout=6)
        try:
            return context.wrap_socket(raw, server_hostname=name)
        except Exception:
            raw.close()
            raise

    def https(self, name, path, headers=None, body=None):
        connection = http.client.HTTPConnection(name)
        connection.sock = self.connect(name)
        self.addCleanup(connection.close)
        connection.request("GET" if body is None else "POST", path, body, headers or {"Host": name})
        return connection.getresponse()

    def test_selfhost_bootstrap_and_upgrade_keep_origin(self):
        relay, web = DOMAINS["BRIDGE_DOMAIN"], DOMAINS["BRIDGE_WEB_DOMAIN"]
        token = "/.well-known/acme-challenge/token-valid_123"
        self.render("acme-http")
        process = self.start()

        def challenge(host, path):
            connection = http.client.HTTPConnection("127.0.0.1", self.http_port, timeout=6)
            with closing(connection):
                connection.request("GET", path, headers={"Host": host})
                response = connection.getresponse()
                return response.status, response.read()

        self.assertEqual(challenge(relay, token), (200, b"challenge-token"))
        self.assertEqual(challenge(web, token), (200, b"challenge-token"))
        for host, path in ((relay, "/v1/capabilities"), (relay, token + ".bak"), ("other.example.test", token)):
            self.assertEqual(challenge(host, path)[0], 404)
        self.stop(process)
        deployment = self.deployment((relay, web))
        expected = self.issue_fixture((relay, web))
        acme_nginx.deploy(deployment)
        self.render("cloud", "acme-http")
        self.start()
        acme_nginx.verify(deployment, expected, expiry=True)
        for name in (relay, web):
            origin = f"https://{name}:{self.https_port}"
            headers = {"Host": origin.removeprefix("https://"), "Origin": origin}
            echoed = json.loads(self.https(name, "/headers", headers).read())
            self.assertEqual(echoed["Host"], headers["Host"])
            self.assertEqual(echoed["Origin"], origin)
        self.assertEqual(challenge(relay, token), (200, b"challenge-token"))
        self.assertEqual(challenge(relay, "/")[0], 404)

    def test_official_routing_proxy_and_streams_survive_reload(self):
        names = [value for key, value in DOMAINS.items() if key != "BRIDGE_WEB_DOMAIN"]
        cloud, admin, www, apex = names
        deployment = self.deployment(names, exact_sans=True)
        self.issue_fixture((*names, "extra.example.test"))
        with self.assertRaisesRegex(ValueError, "SANs must match"):
            acme_nginx.deploy(deployment)
        self.issue_fixture(names)
        acme_nginx.deploy(deployment)
        self.render("personal-site")
        self.start()
        self.assertEqual(self.https(www, "/").read(), b"Development journal\n")
        self.assertEqual(self.https(www, "/v1/capabilities").status, 404)
        redirect = self.https(apex, "/path%20encoded?query=1&other=2")
        self.assertEqual((redirect.status, redirect.getheader("Location")), (301, f"https://{www}/path%20encoded?query=1&other=2"))
        with self.assertRaises(ssl.SSLError):
            self.connect("other.example.test")
        for name in (cloud, admin):
            response = self.https(name, "/headers", {
                "Host": name, "Origin": f"https://{name}", "X-Forwarded-For": "192.0.2.19",
                "X-Forwarded-Host": "other.example.test", "X-Forwarded-Proto": "http", "Forwarded": "for=192.0.2.19",
            })
            echoed = json.loads(response.read())
            self.assertRegex(echoed.pop('X-Request-ID'), r'^[a-f0-9]{32}$')
            self.assertEqual(echoed, {
                "Host": name, "Origin": f"https://{name}", "X-Forwarded-For": "127.0.0.1",
                "X-Forwarded-Proto": "https", "X-Real-IP": "127.0.0.1", "Accept-Encoding": "identity",
            })
        payload = b"a" * (20 * 1024 * 1024)
        self.assertEqual(json.loads(self.https(cloud, "/upload", body=payload).read()), {"size": len(payload)})
        self.assertEqual(self.https(cloud, "/upload", {"Host": cloud, "Content-Length": str(len(payload) + 1)}, b"").status, 413)
        sse = self.https(cloud, "/events")
        self.assertEqual(sse.readline(), b"data: before\n")
        with self.connect(cloud) as websocket, websocket.makefile("rb") as stream:
            websocket.sendall((f"GET /echo-wss HTTP/1.1\r\nHost: {cloud}\r\n"
                               "Connection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\n"
                               "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n").encode())
            self.assertIn(b"101", stream.readline())
            while stream.readline() not in {b"\r\n", b""}:
                pass
            self.assertEqual(stream.read(8), b"\x81\x06before")
            updated = self.issue_fixture(names)
            with patch.object(acme_nginx, "nginx", self.nginx):
                acme_nginx.deploy(deployment)
            acme_nginx.verify(deployment, updated, expiry=True)
            self.backend.continue_stream.set()
            self.assertEqual(stream.read(7), b"\x81\x05after")
            self.assertEqual(sse.read(), b"\ndata: after!\n\n")

    def test_access_logs_cover_requests_without_query_or_auth_secrets(self):
        names = [value for key, value in DOMAINS.items() if key != 'BRIDGE_WEB_DOMAIN']
        self.issue_fixture(names)
        acme_nginx.deploy(self.deployment(names, exact_sans=True))
        self.render('personal-site')
        self.start()
        response = self.https(names[0], '/headers?token=query-secret', {
            'Host': names[0], 'Authorization': 'Bearer header-secret', 'Cookie': 'session=cookie-secret',
            'X-Request-ID': 'forged', 'X-Bridge-Role': 'mobile',
            'X-Bridge-Scope': '11111111-1111-4111-8111-111111111111', 'Connection': 'close',
        })
        echoed = json.loads(response.read())
        self.https(names[2], '/absent', {'Host': names[2], 'Connection': 'close'}).read()
        log = self.root / 'access.jsonl'
        for _ in range(100):
            if log.exists() and len(log.read_text().splitlines()) >= 2:
                break
            threading.Event().wait(0.02)
        raw = log.read_text()
        for secret in ('query-secret', 'header-secret', 'cookie-secret', 'forged'):
            self.assertNotIn(secret, raw)
        rows = [json.loads(line) for line in raw.splitlines()]
        request = next(row for row in rows if row['path'] == '/headers')
        self.assertEqual(request['request_id'], echoed['X-Request-ID'])
        self.assertEqual(request['role'], 'mobile')
        self.assertEqual(request['status'], 200)
        self.assertEqual(next(row for row in rows if row['path'] == '/absent')['status'], 404)

    def test_failure_preserves_live_cert_and_retry_does_not_issue(self):
        relay, web = DOMAINS["BRIDGE_DOMAIN"], DOMAINS["BRIDGE_WEB_DOMAIN"]
        deployment = self.deployment((relay, web), acme_home=self.acme, acme_state=self.acme)
        original = self.issue_fixture((relay, web), days=7)
        acme_nginx.deploy(deployment)
        self.render("cloud")
        self.start()
        for fullchain, names in ((False, (relay, web)), (True, (relay,))):
            self.issue_fixture(names, fullchain=fullchain)
            with self.assertRaisesRegex(ValueError, "openssl verify"):
                acme_nginx.deploy(deployment)
            acme_nginx.verify(deployment, original)
        self.issue_fixture((relay, web))
        bad_key = self.incoming / acme_nginx.KEY
        bad_key.write_bytes(self.root.joinpath("ca.key").read_bytes())
        with self.assertRaisesRegex(ValueError, "do not match"):
            acme_nginx.deploy(deployment)
        with self.assertRaisesRegex(ValueError, "expires in less than 21 days"):
            acme_nginx.verify(deployment, original, expiry=True)
        updated = self.issue_fixture((relay, web))
        with patch.object(acme_nginx, "nginx", side_effect=subprocess.CalledProcessError(1, ["nginx", "-t"])):
            with self.assertRaises(subprocess.CalledProcessError):
                acme_nginx.deploy(deployment)
        self.assertEqual(acme_nginx.fingerprint(self.tls / "current" / acme_nginx.CERT), original)
        acme_nginx.verify(deployment, original)
        runner = self.acme / "acme.sh"
        runner.write_text("#!/bin/sh\n[ \"$1\" = --cron ] && [ \"$ACME_PACKAGED\" = 1 ] || exit 2\nexit 1\n")
        runner.chmod(0o700)
        with patch.object(acme_nginx, "nginx", self.nginx):
            with self.assertRaisesRegex(ValueError, "acme.sh reported a renewal or installation failure"):
                acme_nginx.renew(deployment)
        acme_nginx.verify(deployment, updated, expiry=True)


if __name__ == "__main__":
    unittest.main()
