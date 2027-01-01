# syntax=docker/dockerfile:1
FROM golang:1.27.3 AS go-build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/sean ./cmd/sean

FROM python:3.11-slim AS py-deps
WORKDIR /app
COPY requirements.txt ./
RUN pip install --no-cache-dir -r requirements.txt

FROM python:3.11-slim
WORKDIR /app
COPY --from=go-build /out/sean /usr/local/bin/sean
COPY --from=py-deps /usr/local/lib/python3.11/site-packages /usr/local/lib/python3.11/site-packages
COPY python/ ./python/
# Optional C-end client compatibility adapters (manual start/stop from the admin console).
COPY integrations/client-adapters/ ./integrations/client-adapters/
COPY integrations/agent-turn-hook/ ./integrations/agent-turn-hook/
ENV PYTHONPATH=/app/python     SEAN_PYTHON=python     SEAN_DATA_DIR=/data     SEAN_CACHE_DIR=/cache     SEAN_WORKER_MODE=embedded
EXPOSE 8000 8765
ENTRYPOINT ["sean"]
