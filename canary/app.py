# Tells the probe (publisher/internal/canary) what reached this app: the names
# of cookies and headers, never their values.
import json
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        cookies = [
            pair.split("=", 1)[0].strip()
            for header in self.headers.get_all("Cookie", [])
            for pair in header.split(";")
            if pair.strip()
        ]
        body = json.dumps(
            {
                "canary": True,
                "cookies": cookies,
                "headers": sorted({name.lower() for name in self.headers}),
                "user": self.headers.get("X-Apps-User", ""),
                "first_name": self.headers.get("X-Apps-First-Name", ""),
                "last_name": self.headers.get("X-Apps-Last-Name", ""),
                "user_id": self.headers.get("X-Apps-User-Id", ""),
            }
        ).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


ThreadingHTTPServer(("0.0.0.0", 8080), Handler).serve_forever()
