"""Synthetic OTLP span validation (T-57, map §2.2 item 32).

Unlike the InMemorySpanExporter tests, this exercises the real wire path:
IdentityProcessor + SanitizingExporter(OTLPSpanExporter) --OTLP/HTTP
application/x-protobuf--> a local receiver, then decodes the
ExportTraceServiceRequest server-side. No Collector, Langfuse, model or
real worker turn is involved; the span is synthetic and fully local.
"""

import json
import sys
import threading
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "shared/lib/telemetry"))

from opentelemetry import trace
from opentelemetry.exporter.otlp.proto.http.trace_exporter import OTLPSpanExporter
from opentelemetry.proto.collector.trace.v1 import trace_service_pb2
from opentelemetry.sdk.resources import Resource
from opentelemetry.sdk.trace import TracerProvider
from opentelemetry.sdk.trace.export import SimpleSpanProcessor

import at_telemetry as telemetry


class _Receiver(BaseHTTPRequestHandler):
    requests = []

    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", "0")))
        type(self).requests.append(
            {"method": self.command, "path": self.path,
             "content_type": self.headers.get("Content-Type"), "body": body})
        payload = trace_service_pb2.ExportTraceServiceResponse().SerializeToString()
        self.send_response(200)
        self.send_header("Content-Type", "application/x-protobuf")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def log_message(self, *args):
        pass


@pytest.fixture()
def receiver():
    _Receiver.requests = []
    server = ThreadingHTTPServer(("127.0.0.1", 0), _Receiver)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    yield f"http://127.0.0.1:{server.server_address[1]}/v1/traces"
    server.shutdown()
    server.server_close()


def _any_value(value):
    if value.HasField("string_value"):
        return value.string_value
    if value.HasField("bool_value"):
        return value.bool_value
    if value.HasField("int_value"):
        return value.int_value
    if value.HasField("double_value"):
        return value.double_value
    if value.HasField("array_value"):
        return [_any_value(item) for item in value.array_value.values]
    if value.HasField("kvlist_value"):
        return {kv.key: _any_value(kv.value) for kv in value.kvlist_value.values}
    return None


def _decoded_spans(endpoint, monkeypatch):
    """Create a local provider wired to the real OTLP exporter; return tracer."""
    provider = TracerProvider(resource=Resource.create({
        "service.name": "agentteams-worker",
        "agentteams.worker.name": "t57-span-w1",
        "agentteams.runtime": "qwenpaw",
    }))
    provider.add_span_processor(telemetry.IdentityProcessor())
    provider.add_span_processor(SimpleSpanProcessor(
        telemetry.SanitizingExporter(OTLPSpanExporter(endpoint=endpoint))))
    return provider


from contextlib import contextmanager


@contextmanager
def _worker_turn(provider, task_id, room_id=None):
    """Local-tracer equivalent of telemetry.operation().

    telemetry.operation() uses the global tracer provider, which a test
    cannot reliably own (set_tracer_provider is once-only per process);
    drive the local provider directly with the same correlation fields.
    """
    fields = {"agentteams.task.id": task_id, "agentteams.turn.id": uuid.uuid4().hex}
    if room_id:
        fields["agentteams.room.id"] = room_id
        fields["agentteams.session.id"] = telemetry.session_key(room_id)
    token = telemetry._correlation.set(fields)
    try:
        with provider.get_tracer("agentteams.worker").start_as_current_span(
                "worker.turn") as span:
            yield span
    finally:
        telemetry._correlation.reset(token)


def _spans_from_requests():
    assert _Receiver.requests, "receiver saw no OTLP request"
    spans = []
    for request in _Receiver.requests:
        assert request["method"] == "POST"
        assert request["path"] == "/v1/traces"
        assert request["content_type"] == "application/x-protobuf"
        parsed = trace_service_pb2.ExportTraceServiceRequest.FromString(request["body"])
        for resource_span in parsed.resource_spans:
            resource = {kv.key: _any_value(kv.value) for kv in resource_span.resource.attributes}
            for scope_span in resource_span.scope_spans:
                for span in scope_span.spans:
                    spans.append({
                        "name": span.name,
                        "trace_id": span.trace_id.hex(),
                        "span_id": span.span_id.hex(),
                        "parent_span_id": span.parent_span_id.hex(),
                        "resource": resource,
                        "attributes": {kv.key: _any_value(kv.value) for kv in span.attributes},
                    })
    return spans


def test_synthetic_worker_turn_span_over_otlp_http(receiver, monkeypatch):
    monkeypatch.setenv("AGENTTEAMS_WORKER_NAME", "t57-span-w1")
    monkeypatch.setenv("AGENTTEAMS_OTEL_RUNTIME", "qwenpaw")
    monkeypatch.setenv("AGENTTEAMS_OTEL_CAPTURE_CONTENT", "true")
    monkeypatch.setenv("MODEL_API_KEY", "synthetic-secret-12345")
    provider = _decoded_spans(receiver, monkeypatch)
    try:
        tracer = provider.get_tracer("agentteams.worker")
        with _worker_turn(provider, "t57-span-task-1", room_id="!t57-span:matrix") as root:
            with tracer.start_as_current_span("tool.lookup", attributes={
                "gen_ai.operation.name": "execute_tool",
                "gen_ai.tool.name": "lookup",
                "api_key": "synthetic-secret-12345",
            }) as child:
                telemetry.set_io(child, input={"query": "synthetic",
                                               "api_key": "synthetic-secret-12345"},
                                 output={"result": "ok"})
        provider.force_flush()
    finally:
        provider.shutdown()

    spans = _spans_from_requests()
    assert len(spans) == 2, spans
    root, child = sorted(spans, key=lambda s: bool(s["parent_span_id"]))
    assert root["name"] == "worker.turn"
    assert len(root["trace_id"]) == 32 and len(root["span_id"]) == 16
    assert root["trace_id"] != "0" * 32 and root["span_id"] != "0" * 16
    assert child["trace_id"] == root["trace_id"]
    assert child["parent_span_id"] == root["span_id"]
    assert root["resource"]["service.name"] == "agentteams-worker"
    assert root["resource"]["agentteams.worker.name"] == "t57-span-w1"
    attrs = root["attributes"]
    assert attrs["agentteams.worker.name"] == "t57-span-w1"
    assert attrs["agentteams.runtime"] == "qwenpaw"
    assert attrs["agentteams.task.id"] == "t57-span-task-1"
    assert attrs["langfuse.user.id"] == "t57-span-w1"
    assert attrs["langfuse.trace.name"] == "worker.turn"
    assert "worker-turn" in attrs["langfuse.trace.tags"]
    assert "task:t57-span-task-1" in attrs["langfuse.trace.tags"]
    assert attrs["langfuse.session.id"]
    # Secret redaction survives the wire encoding.
    assert "synthetic-secret-12345" not in json.dumps(spans)
    assert child["attributes"]["api_key"] == "[REDACTED]"
    assert child["attributes"]["langfuse.observation.type"] == "tool"
    assert json.loads(child["attributes"]["langfuse.observation.input"])["api_key"] == "[REDACTED]"


def test_synthetic_span_with_content_capture_off_strips_content(receiver, monkeypatch):
    monkeypatch.setenv("AGENTTEAMS_WORKER_NAME", "t57-span-w1")
    monkeypatch.setenv("AGENTTEAMS_OTEL_RUNTIME", "qwenpaw")
    monkeypatch.setenv("AGENTTEAMS_OTEL_CAPTURE_CONTENT", "false")
    provider = _decoded_spans(receiver, monkeypatch)
    try:
        with _worker_turn(provider, "t57-span-task-2") as span:
            telemetry.set_io(span, input={"prompt": "PRIVATE PROMPT"}, output={"answer": "ok"})
        provider.force_flush()
    finally:
        provider.shutdown()

    (span,) = _spans_from_requests()
    assert span["name"] == "worker.turn"
    assert span["attributes"]["agentteams.worker.name"] == "t57-span-w1"
    assert span["attributes"]["agentteams.task.id"] == "t57-span-task-2"
    for key in ("langfuse.observation.input", "langfuse.observation.output",
                "langfuse.trace.input", "langfuse.trace.output",
                "gen_ai.input", "gen_ai.output"):
        assert key not in span["attributes"], key
    assert "PRIVATE PROMPT" not in json.dumps(span["attributes"])
