"""Application assertions for restore-drill.py, run on the isolated DB loopback."""
import base64
import http.client
import json
import os
import secrets
import time


def api(method, path, body=None, token="", status=200):
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    conn = http.client.HTTPConnection("127.0.0.1", 55555, timeout=5)
    try:
        conn.request(method, "/api/v1" + path, json.dumps(body) if body else None, headers)
        response = conn.getresponse()
        if response.status != status:
            raise AssertionError(f"{path}: HTTP {response.status}, expected {status}")
        return json.loads(response.read())
    finally:
        conn.close()


def ready(port):
    for _ in range(60):
        conn = http.client.HTTPConnection("127.0.0.1", port, timeout=2)
        try:
            conn.request("GET", "/readyz")
            if conn.getresponse().status == 200:
                return
        except OSError:
            pass
        finally:
            conn.close()
        time.sleep(0.25)
    raise AssertionError(f"service on {port} did not become ready")


def handshake(ticket, expected):
    headers = {"Origin": "http://localhost:5173", "Upgrade": "websocket",
               "Connection": "Upgrade", "Sec-WebSocket-Version": "13",
               "Sec-WebSocket-Key": base64.b64encode(secrets.token_bytes(16)).decode()}
    conn = http.client.HTTPConnection("127.0.0.1", 8090, timeout=5)
    try:
        conn.request("GET", "/ws?ticket=" + ticket, headers=headers)
        status = conn.getresponse().status
        if status != expected:
            raise AssertionError(f"WS handshake HTTP {status}, expected {expected}")
    finally:
        conn.close()


def exercise():
    ready(55556)
    ready(8091)
    todo_id = os.environ.get("TODO_ID", "")
    tokens = []
    for user in ("alice", "bob"):
        body = {"email": user + "@example.test", "password": os.environ["DRILL_PASSWORD"]}
        if not todo_id:
            api("POST", "/auth/register", body, status=201)
        tokens.append(api("POST", "/auth/login", body)["token"])
    title = "恢复演练 🔧"
    if not todo_id:
        todo_id = api("POST", "/todos", {"title": title}, tokens[0], 201)["id"]
    path = "/todos/" + todo_id
    item = api("GET", path, token=tokens[0])
    if item["title"] != title or item["id"] != todo_id:
        raise AssertionError("wrong Todo or corrupted UTF-8 content")
    api("GET", path, token=tokens[1], status=404)
    ticket = api("POST", "/ws/ticket", token=tokens[0])["ticket"]
    handshake(ticket, 101)
    handshake(ticket, 401)
    print(todo_id)


if __name__ == "__main__":
    exercise()
