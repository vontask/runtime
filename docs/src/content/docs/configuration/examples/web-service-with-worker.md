---
title: A web service with a worker
description: A web service that hands slow work to two workers through a queue, with settings that all of them share.
status: experimental
sidebar:
    order: 1
---

A web request should be answered quickly, even if the work behind it takes a while. The usual solution is a queue: the
web service accepts the task and stores it, and a worker carries it out. This example creates reports that way. The
programs are short, because the point is how three applications share what they have in common.

```text
reports              address and password of the queue
├── queue            the queue, with a volume
└── service          image, Python packages, and the code that connects to the queue
    ├── web          answers requests
    └── worker       does the work, in two instances
```

Each setting is at the place where everything beneath it needs it. The queue does not run Python, so what concerns only
the two programs is one level lower, on `reports/service`.

You need a workspace with the environment `production`, and an agent on a machine whose ports 6379 and 8090 are free.
Know the address at which containers can reach the machine, such as its address in your private network. `127.0.0.1`
does not work, as [Networking](/docs/runtime/applications/networking#the-address-of-the-machine) explains.

## 1. Create the groups, the applications, and the password

```sh
runtime group create reports
runtime application create reports/queue
runtime group create reports/service
runtime application create reports/service/web
runtime application create reports/service/worker

openssl rand -hex 24 | runtime secret create queue-password --scope reports
```

Nobody has to know the password. The queue and the programs receive the same one from the group.

## 2. Describe the queue

`queue.yaml` runs Valkey, an open-source server that is compatible with Redis:

```yaml
image: valkey/valkey:8-alpine
command: [sh, -c, 'exec valkey-server --requirepass "$PASSWORD" --appendonly yes --dir /data']
mount: /config
environment:
  PASSWORD: ${queue.password}
ports:
  - name: queue
    container: 6379
    host: 6379
volumes:
  - name: data
    mount: /data
readiness:
  kind: tcp
  port: queue
  timeoutSeconds: 30
resources:
  memoryBytes: 67108864
  cpuMillis: 100
```

The volume and `--appendonly` keep waiting tasks through a restart. The port is open on every address of the machine, so
block it from the internet in front of the machine. The password alone should not have to hold off everybody.

## 3. Describe what the programs share

`service.yaml` is the part of the workload that is the same for both:

```yaml
image: python:3.13-alpine
mount: /app
environment:
  PYTHONUNBUFFERED: "1"
  QUEUE_HOST: ${queue.host}
  QUEUE_PASSWORD: ${queue.password}
install:
  script: pip install --no-cache-dir --target . redis==6.4.0
resources:
  memoryBytes: 67108864
  cpuMillis: 100
```

`install` downloads the Python package once for each instance and then only when this line changes. For a larger
program, you would build an image that contains everything, and name it here instead.

`jobs.py` connects to the queue:

```python
import os

import redis

queue = redis.Redis(
    host=os.environ["QUEUE_HOST"],
    password=os.environ["QUEUE_PASSWORD"],
    decode_responses=True,
)
```

## 4. Describe the web service

`web.yaml` adds only what differs from the group:

```yaml
command: [python, /app/web.py]
ports:
  - name: web
    container: 8000
    host: 8090
readiness:
  kind: http
  port: web
  path: /health
  timeoutSeconds: 30
stopSeconds: 10
```

`web.py` stores a task for every `POST` and returns the address at which the result will appear. `/health` asks the
queue, because the service can do nothing without it:

```python
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from jobs import queue


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/health":
            queue.ping()
            self.answer(200, "ok")
        else:
            self.answer(200, queue.get(self.path) or "not finished yet")

    def do_POST(self):
        report = f"/reports/{uuid.uuid4()}"
        queue.rpush("reports", report)
        self.answer(202, report)

    def answer(self, status, text):
        self.send_response(status)
        self.end_headers()
        self.wfile.write(f"{text}\n".encode())


ThreadingHTTPServer(("", 8000), Handler).serve_forever()
```

## 5. Describe the worker

A worker has no port to ask, so `worker.yaml` recognises by its output that it is ready. `stopSeconds` is longer than
the longest task:

```yaml
command: [python, /app/worker.py]
readiness:
  kind: console
  pattern: "^Waiting for reports"
  timeoutSeconds: 30
stopSeconds: 60
```

`worker.py` takes one task after the other. On `SIGTERM` it finishes the current one before it ends, so a deployment
interrupts no work:

```python
import signal
import time

from jobs import queue

stopping = False


def stop(*_):
    global stopping
    stopping = True


signal.signal(signal.SIGTERM, stop)
print("Waiting for reports")

while not stopping:
    job = queue.blpop("reports", timeout=2)

    if job:
        report = job[1]
        print("Working on", report)
        time.sleep(5)
        queue.set(report, "The report is ready", ex=3600)
        print("Finished", report)
```

The pause stands for real work. A worker that crashes loses the task in hand, because `blpop` removes it from the queue.
If that matters, use a library that returns unfinished tasks, and let every task be repeatable.

## 6. Publish everything together

Replace `10.20.0.11` with the address of your machine:

```sh
runtime draft create "Add the report service"
runtime draft set variable "Add the report service" reports queue.host --value 10.20.0.11
runtime draft set variable "Add the report service" reports queue.password --secret queue-password

runtime draft set workload "Add the report service" reports/queue -f queue.yaml
runtime draft set workload "Add the report service" reports/service -f service.yaml
runtime draft set file "Add the report service" reports/service jobs.py -f jobs.py

runtime draft set workload "Add the report service" reports/service/web -f web.yaml
runtime draft set file "Add the report service" reports/service/web web.py -f web.py
runtime draft set workload "Add the report service" reports/service/worker -f worker.yaml
runtime draft set file "Add the report service" reports/service/worker worker.py -f worker.py

runtime draft preview "Add the report service"
runtime draft publish "Add the report service"
```

## 7. Deploy in order

The queue has to be ready first, since the others need it to start:

```sh
runtime target set reports/queue --env production --provider docker --replicas 1
runtime target set reports/service/web --env production --provider docker --replicas 1
runtime target set reports/service/worker --env production --provider docker --replicas 2

runtime deploy reports/queue --env production --wait
runtime deploy reports/service/web --env production --wait
runtime deploy reports/service/worker --env production --wait
```

Runtime does not know that one application depends on another, so a script that deploys all three should keep this
order.

## Check the result

Request a report on the machine, and ask for it again after a few seconds:

```sh
report=$(curl -s -X POST http://127.0.0.1:8090/reports)
curl "http://127.0.0.1:8090$report"
sleep 6
curl "http://127.0.0.1:8090$report"
```

```text
not finished yet
The report is ready
```

If you request several at once, the output shows how the two workers share them:

```cli
runtime console history worker-production-0 --app reports/service/worker --env production
```

## Adapt it

**More work.** `runtime target scale reports/service/worker 4 --env production` adds workers. They need no port, so any
number fits on one machine as long as its memory suffices.

**A new password.** Add a version to the secret, create releases, and deploy the queue first and the programs directly
after it. Valkey accepts only one password here, so connections fail in between.
[Replacing a secret](/docs/runtime/configuration/secrets#replacing-a-secret) describes the steps.

**Another environment.** Deploy the same applications to `staging`, and define `queue.host` for that environment if its
queue runs on another machine.
