"""Exercise dispatch transitions on one disposable database and real broker."""
import json
import subprocess
import time
from urllib.request import Request, urlopen


def check_transition(stack):
    def post(path, payload):
        request = Request(stack.base + "/v1/" + path, json.dumps(payload).encode(),
                          {"Content-Type": "application/json"})
        with urlopen(request, timeout=5) as response:
            data = response.read()
            return json.loads(data) if data else None

    def restart(mode, blocked=False):
        if stack.process.poll() is None:
            stack.process.terminate()
            stack.process.wait(timeout=15)
            stack.log.close()
        stack.env["WE_DISPATCH_MODE"] = mode
        if blocked:
            result = subprocess.run([stack.binary], env=stack.env, capture_output=True,
                                    text=True, timeout=15)
            assert result.returncode and "drain" in result.stderr + result.stdout, result
        else:
            stack.start()

    name = "transition"
    stack.docker("exec", stack.broker, "kafka-topics", "--bootstrap-server", "localhost:9094",
                 "--create", "--topic", "workflow.jobs." + name, "--partitions", "1",
                 "--replication-factor", "1")
    post("definitions", {"id": name, "name": name, "steps": [
        {"id": "work", "type": "SERVICE_TASK", "name": name, "jobType": name, "nextStep": "end"},
        {"id": "end", "name": "end", "type": "END"}]})
    restart("polling")
    post("instances", {"definitionId": name})
    restart("kafka_outbox", blocked=True)
    restart("polling")
    job = post("jobs/poll", {"jobTypes": [name], "workerId": "w"})["jobs"][0]
    restart("kafka_outbox", blocked=True)
    restart("polling")
    post("jobs/" + job["id"] + "/complete", {"workerId": "w"})
    restart("kafka_outbox")
    post("instances", {"definitionId": name})
    for _ in range(60):
        if stack.sql("SELECT count(*) FROM audit_log WHERE kind='DISPATCHED_VIA_BROKER'") == "1":
            break
        time.sleep(0.2)
    else:
        raise AssertionError("relay did not publish the Kafka job")
    restart("polling", blocked=True)
    restart("kafka_outbox")
    job_id = stack.sql("SELECT id FROM job WHERE status='UNLOCKED'")
    post("jobs/" + job_id + "/complete", {"workerId": "w"})
    restart("polling")
    assert stack.sql("SELECT count(*) FROM job WHERE status='COMPLETED'") == "2"
    print("PASS polling and Kafka transitions")
