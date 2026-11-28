#!/usr/bin/env python3
"""M0 用的假上游：模拟内网 Tomcat（Apache-Coyote）的行为。

只在本地验证 portal 的反代/改写用，不参与部署。

    python scripts/fake-upstream.py --port 20011
    curl -H 'Host: demo.example.com' -i http://127.0.0.1:9000/demo/

关键行为（和真实的省基层卫生系统一致）：
  GET /demo/            → 302，Location 用「请求里的 Host」拼成绝对地址
  GET /demo/index.html  → 200 HTML（相对路径资源）
  GET /demo/resources/* → 200 静态资源
"""
from __future__ import annotations

import argparse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PAGE = """<!doctype html><html><head><meta charset="utf-8"><title>Fake CHIS</title>
<link href="resources/chis/css/login.css" rel="stylesheet"></head>
<body><h1>某内网业务系统（假站点）</h1>
<p>你看到的 Host 是：<code>{host}</code></p>
<p>当前时间：{now}</p></body></html>"""


class Handler(BaseHTTPRequestHandler):
    server_version = "Apache-Coyote/1.1"

    def do_GET(self) -> None:  # noqa: N802
        path = self.path.split("?")[0]
        if path == "/demo/" or path == "/demo":
            # 老系统就是这样生成绝对跳转的：拿请求的 Host 拼
            self.send_response(302)
            self.send_header("Location", f"http://{self.headers.get('Host')}/demo/index.html")
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        if path == "/demo/index.html":
            body = PAGE.format(host=self.headers.get("Host"), now=self.date_time_string())
            self._send(body.encode(), "text/html; charset=utf-8")
            return
        if path.startswith("/demo/resources/"):
            self._send(b"/* fake css */\n", "text/css")
            return
        self.send_response(404)
        self.send_header("Content-Length", "0")
        self.end_headers()

    def _send(self, body: bytes, ctype: str) -> None:
        self.send_response(200)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, fmt: str, *args) -> None:  # 静音
        pass


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--port", type=int, default=20011)
    ap.add_argument("--bind", default="127.0.0.1")
    args = ap.parse_args()
    srv = ThreadingHTTPServer((args.bind, args.port), Handler)
    print(f"fake upstream on http://{args.bind}:{args.port}/demo/")
    srv.serve_forever()


if __name__ == "__main__":
    main()
