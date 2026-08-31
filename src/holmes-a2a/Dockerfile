# Small, no build toolchain, non-root. The A2A protocol surface here is three
# endpoints, so the dependency set stays deliberately tiny.
FROM python:3.12-slim

WORKDIR /app

COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt

COPY shim.py .

# kagent's BYO contract: the agent MUST serve A2A on 8080.
ENV PORT=8080
EXPOSE 8080

RUN useradd -u 10001 -r -s /usr/sbin/nologin shim
USER 10001

CMD ["uvicorn", "shim:app", "--host", "0.0.0.0", "--port", "8080"]
