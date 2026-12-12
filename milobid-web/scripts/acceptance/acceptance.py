#!/usr/bin/env python3
"""Bounded acceptance runner for a disposable Web deployment.

A normal run reads TEXT_API_KEY/TEXT_BASE_URL/TEXT_MODEL_NAME from the
explicit test config and connects to a loopback Web deployment.
--parse-only skips model calls and validates only the upload/parser path.
"""
import argparse
import io
import ipaddress
import json
import re
import secrets
import time
from pathlib import Path
from urllib.error import HTTPError
from urllib.parse import urlsplit
from urllib.request import HTTPRedirectHandler, Request, build_opener
from xml.etree import ElementTree
from xml.sax.saxutils import escape
from zipfile import ZIP_DEFLATED, ZipFile

W = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
R = "http://schemas.openxmlformats.org/package/2006/relationships"
DOCX = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
PROJECT = "合成验收园区巡检项目"
TECH = "现场巡检方案"
BUSINESS = "商务承诺书"
RULES = "商务条款响应表"
CONFIRMED = "合成验收供应商甲"
MODES = {"technical": "standalone-technical", "business": "standalone-business", "full": "response-file"}
FAILURES = {"failed", "error", "interrupted", "cancelled"}


class Failed(Exception):
    pass


class LocalOnly(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        raise Failed("HTTP redirect is forbidden for the disposable runner")


def check(value, reason):
    if not value:
        raise Failed(reason)


def load_model(path):
    check(path.is_file(), "model test config is missing")
    values = {}
    for line in path.read_text().splitlines():
        match = re.match(r"\s*(TEXT_API_KEY|TEXT_BASE_URL|TEXT_MODEL_NAME)\s*=(.*)$", line)
        if match:
            values[match[1]] = match[2].strip().strip("'\"")
    check(values.get("TEXT_API_KEY"), "TEXT_API_KEY is missing")
    base_url = values.get("TEXT_BASE_URL", "").rstrip("/")
    parsed = urlsplit(base_url)
    check(parsed.scheme == "https" and parsed.hostname and parsed.username is None
          and not parsed.query and not parsed.fragment, "TEXT_BASE_URL must be an HTTPS API base URL")
    check(values.get("TEXT_MODEL_NAME"), "TEXT_MODEL_NAME is missing")
    return {
        "provider": "custom",
        "base_url": base_url,
        "api_key": values["TEXT_API_KEY"],
        "model": values["TEXT_MODEL_NAME"],
        "output_token_limit": 8192,
        "concurrency_limit": 1,
        "context_length_limit": 32768,
    }


class Client:
    def __init__(self, base, password):
        parsed = urlsplit(base)
        check(parsed.scheme == "http" and parsed.hostname and
              ipaddress.ip_address(parsed.hostname).is_loopback and
              not parsed.username and parsed.path in ("", "/") and not parsed.query and not parsed.fragment,
              "base must be a loopback HTTP URL")
        self.base = base.rstrip("/")
        self.open = build_opener(LocalOnly())
        self.headers = {}
        self.end = time.monotonic() + 720
        self.answered = set()
        login = self.post("/auth/login", {"email": "admin@local", "password": password})
        self.headers["Authorization"] = "Bearer " + login["accessToken"]
        check(not self.post("/projects/list")["items"], "disposable deployment is not empty")

    def request(self, method, path, payload=None, content_type="application/json", extra=None):
        headers = dict(self.headers)
        headers.update(extra or {})
        data = payload
        if data is not None:
            headers["Content-Type"] = content_type
        req = Request(self.base + "/api" + path, data=data, headers=headers, method=method)
        try:
            with self.open.open(req, timeout=100 if path == "/export/word" else 20) as response:
                return response.read()
        except HTTPError as err:
            try:
                body = json.load(err)
                code = body.get("error", {}).get("code", "unknown")
            except ValueError:
                code = "unknown"
            raise Failed(f"{method} {path} returned HTTP {err.code} ({code})") from None

    def post(self, path, body=None):
        raw = self.request("POST", path, json.dumps({} if body is None else body).encode())
        envelope = json.loads(raw)
        check(envelope.get("ok"), f"{path} failed")
        return envelope.get("data")

    def upload(self, filename, document):
        prepared = self.post("/upload/prepare", {"fileName": filename, "size": len(document)})
        boundary = secrets.token_hex(12)
        header = (
            f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="{filename}"\r\n'
            f"Content-Type: {DOCX}\r\n\r\n"
        ).encode()
        body = header + document + f"\r\n--{boundary}--\r\n".encode()
        raw = self.request("POST", "/upload/raw", body, f"multipart/form-data; boundary={boundary}",
                            {"X-Upload-Id": prepared["id"]})
        envelope = json.loads(raw)
        check(envelope.get("ok"), "/upload/raw failed")
        return envelope["data"]["pseudoPath"]

    def state(self):
        return self.post("/technical-plan/load-state")

    def poll(self, name, predicate):
        end = min(time.monotonic() + 160, self.end)
        while time.monotonic() < end:
            state = self.state()
            if predicate(state):
                return state
            time.sleep(0.8)
        raise Failed(f"{name} timed out")

    def wait_task(self, key, task_id=None, on_state=None):
        def done(state):
            task = state.get(key) or {}
            if task_id and task.get("task_id") != task_id:
                return False
            if on_state:
                on_state(state, task)
            if task.get("status") in FAILURES:
                raise Failed(f"{key} ended with {task.get('status')}")
            if task.get("status") != "success":
                pending = self.post("/agent/get-pending-question") or {}
                question = pending.get("question_id")
                if question and question not in self.answered:
                    self.post("/agent/answer-question", {
                        "question_id": question, "session_id": pending.get("session_id", ""),
                        "custom_answer": "请依据本次合成招标文件继续，缺失的信息标注待填写。",
                    })
                    self.answered.add(question)
            return task.get("status") == "success"
        return self.poll(key, done)


def fixture(mode):
    technical = mode != "business"
    commercial = mode != "technical"

    def paragraph(value, style=""):
        props = f'<w:pPr><w:pStyle w:val="{style}"/></w:pPr>' if style else ""
        return f"<w:p>{props}<w:r><w:t>{escape(value)}</w:t></w:r></w:p>"

    def table(rows):
        grid = '<w:tblGrid><w:gridCol w:w="4200"/><w:gridCol w:w="4200"/></w:tblGrid>'
        body = "".join("<w:tr>" + "".join("<w:tc>" + paragraph(cell) + "</w:tc>" for cell in row) + "</w:tr>" for row in rows)
        return "<w:tbl><w:tblPr/>" + grid + body + "</w:tbl>"

    headings = (["目录"] if mode == "full" else []) + ([TECH] if technical else []) + ([BUSINESS, RULES] if commercial else [])
    body = paragraph(PROJECT + "招标文件", "Heading1")
    body += paragraph("招标编号：QA-BID-001。采购人为合成验收单位甲。项目地点为虚构样例园区。预算为人民币壹万元。")
    body += paragraph("工期30日。每天巡检两次。交付巡检记录，并按记录现场验收。全案为软件测试合成材料。")
    body += paragraph("投标文件组成与格式", "Heading1") + paragraph("投标文件仅包含以下章节，依次为" + "、".join(headings) + "。")
    if technical:
        body += paragraph("技术评分要求", "Heading1") + paragraph("现场巡检方案为技术评分唯一项目，总分60分。评审检查每日频次、记录和现场验收。")
    if commercial:
        body += paragraph("商务评分要求", "Heading1") + paragraph("商务评分40分。商务承诺书须填写投标人名称并承诺现场验收。商务条款响应表逐项填写。")
    for title in headings:
        body += paragraph(title, "Heading1")
        if title == BUSINESS:
            body += paragraph("投标人名称：________") + paragraph("本项目按巡检记录完成现场验收。")
        elif title == RULES:
            body += table([["招标条款", "投标响应及对应页码"], ["提交巡检记录，现场验收", ""]])
        elif title == TECH:
            body += paragraph("提供巡检频次、记录和现场验收的实施说明。")

    parts = {
        "[Content_Types].xml": (
            '<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">'
            '<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>'
            '<Default Extension="xml" ContentType="application/xml"/>'
            '<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>'
            '<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/></Types>'
        ),
        "_rels/.rels": f'<Relationships xmlns="{R}"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>',
        "word/_rels/document.xml.rels": f'<Relationships xmlns="{R}"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>',
        "word/styles.xml": f'<w:styles xmlns:w="{W}"><w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/><w:pPr><w:outlineLvl w:val="0"/></w:pPr></w:style></w:styles>',
        "word/document.xml": f'<w:document xmlns:w="{W}"><w:body>{body}<w:sectPr/></w:body></w:document>',
    }
    output = io.BytesIO()
    with ZipFile(output, "w", ZIP_DEFLATED) as archive:
        for name, payload in parts.items():
            archive.writestr(name, payload)
    return output.getvalue()


def leaves(nodes):
    for node in nodes:
        if node.get("children"):
            yield from leaves(node["children"])
        else:
            yield node


def run_mode(client, mode, output, parse_only):
    client.headers.pop("X-Project-Id", None)
    project = client.post("/projects/create", {"name": f"合成迁移验收 {mode}"})
    client.headers["X-Project-Id"] = project["id"]
    source = fixture(mode)
    filename = f"合成招标-{mode}.docx"
    (output / filename).write_bytes(source)
    imported = client.post("/technical-plan/import-tender-document", [client.upload(filename, source)])
    check(PROJECT in imported.get("markdown", ""), f"{mode} parser missed fixture project")
    print(f"PASS {mode}: isolated project, DOCX upload, parser", flush=True)
    if parse_only:
        return

    model_tasks = [
        "projectOverview", "projectInfo", "partAInfo", "deliveryAndServiceRequirements",
        "responseFileRequirements", "techRequirements", "businessScoring", "discardedBids",
    ]
    client.post("/technical-plan/save-generation-config", {
        "outlineMode": MODES[mode], "globalFactsMode": "omit", "bidSectionMode": "single",
        "outlineWordControlOptions": {"minimumWords": 250, "maximumWords": 1000, "sectionWords": 200},
        "contentGenerationOptions": {"layoutCheck": False},
    })
    client.post("/technical-plan/save-bid-analysis-config", {
        "selectedTaskIds": model_tasks, "mode": "key", "bidSectionMode": "single",
        "bidSectionAutoEnabled": False,
    })
    analysis = client.post("/tasks/start-bid-analysis", {"selected_task_ids": model_tasks})
    client.wait_task("bidAnalysisTask", analysis.get("taskId") if analysis.get("phase") == "analysis-started" else None)
    state = client.post("/technical-plan/load-state")
    foundation = state["projectFoundation"]
    check(foundation["analysisReady"], f"{mode} has unparsed foundation items")
    state = client.post("/technical-plan/save-project-foundation", {
        "revision": foundation["analysisRevision"], "confirmAnalysis": True,
    })
    foundation = state["projectFoundation"]
    client.post("/technical-plan/save-project-foundation", {
        "revision": foundation["revision"], "confirm": True,
        "facts": "- 工期30日。来源：合成招标文件。\n- 每天巡检两次，交付巡检记录并现场验收。",
    })
    print(f"PASS {mode}: tender analysis and confirmed project foundation", flush=True)

    outline_task = client.post("/tasks/start-outline-generation", {"maxLevels": 3})
    outline_id = outline_task["taskId"]

    def confirm(state, task):
        selection = (task.get("stats") or {}).get("outline_selection") or {}
        if selection.get("items") and not selection.get("confirmed"):
            check(selection.get("selected_ids"), f"{mode} outline has no selected IDs")
            if mode != "technical":
                selected = set(selection["selected_ids"])
                proposals = [
                    node for node in leaves(selection["items"])
                    if node["id"] in selected and node.get("title", "").strip() == RULES
                ]
                check(len(proposals) == 1 and proposals[0].get("content_mode") == "rule-page",
                      f"{mode} model did not classify the original response table as a rule page")
            client.post("/tasks/confirm-outline-selection", {
                "taskId": outline_id, "items": selection["items"], "selectedIds": selection["selected_ids"]})

    current = client.wait_task("outlineGenerationTask", outline_id, confirm)
    nodes = list(leaves(current["outlineData"]["outline"]))
    has_ai = any(node.get("content_mode", "ai-generate") == "ai-generate" for node in nodes)
    check(has_ai == (mode != "business"), f"{mode} outline contains unexpected technical modes")
    if mode != "technical" and not current.get("bidTemplateExists"):
        client.post("/tasks/start-bid-template-extraction")
        current = client.poll("business template extraction", lambda state: state.get("bidTemplateExists"))
    check(bool(current.get("bidTemplateExists")) == (mode != "technical"),
          f"{mode} business template status is wrong")
    print(f"PASS {mode}: outline confirmation", flush=True)

    if has_ai:
        global_task = client.post("/tasks/start-global-facts-generation", {"globalFactsMode": "omit"})
        client.wait_task("globalFactsTask", global_task["taskId"])
        print(f"PASS {mode}: global facts", flush=True)

    generation = client.post("/content/generate", {
        "disableImages": True, "disableKnowledge": True, "targetWordsPerSection": 200
    })
    task_id = generation["taskId"]
    confirmed = False

    def review(state, task):
        nonlocal confirmed
        if confirmed or mode == "technical":
            return
        fill = (state.get("contentGenerationRuntime") or {}).get("business_fill") or {}
        if fill.get("phase") != "reviewing":
            return
        review_data = client.post("/technical-plan/get-business-fill-review")
        units = review_data.get("units") or []
        check(units, f"{mode} review has no fields")
        matches = [unit for unit in units if "投标人" in str(unit.get("name", ""))]
        check(matches, f"{mode} review lacks supplier name")
        client.post("/tasks/confirm-business-fill-review", {
            "taskId": task_id, "values": [{"key": matches[0]["key"], "value": CONFIRMED}]})
        confirmed = True

    current = client.wait_task("contentGenerationTask", task_id, review)
    if mode != "technical":
        check(confirmed, f"{mode} skipped business review")
        rule = (current.get("contentGenerationRuntime") or {}).get("rule_page") or {}
        rule_task = current.get("rulePageCompileTask") or {}
        check(rule_task.get("status") == "success" and rule.get("status") == "success"
              and rule.get("table_count", 0) > 0,
              f"{mode} rule-page compilation incomplete")
    if has_ai:
        check(any(node.get("content") for node in leaves(current["outlineData"]["outline"])),
              f"{mode} technical content empty")
    export = client.post("/export/word")
    check(export.get("success") and export.get("assetId"), f"{mode} Word export failed")
    document = client.request("GET", f"/assets/{export['assetId']}/download")
    with ZipFile(io.BytesIO(document)) as archive:
        check(archive.testzip() is None, f"{mode} invalid DOCX")
        root = ElementTree.fromstring(archive.read("word/document.xml"))
    text = "".join(node.text or "" for node in root.iter(f"{{{W}}}t"))
    if has_ai:
        check(any(node["title"] in text for node in nodes if node.get("content_mode") == "ai-generate"),
              f"{mode} generated technical headings absent from Word")
    if mode != "technical":
        check(CONFIRMED in text and root.find(f".//{{{W}}}tbl") is not None,
              f"{mode} missing confirmed business table")
        check("{{页码:" not in text, f"{mode} raw page marker leaked")
    if mode == "full":
        field_instructions = [part.text or "" for part in root.iter(f"{{{W}}}instrText")]
        field_instructions += [part.get(f"{{{W}}}instr", "") for part in root.iter(f"{{{W}}}fldSimple")]
        check(any(re.search(r"\bTOC\b", instruction) for instruction in field_instructions),
              "full Word export has no TOC field")
    (output / f"合成投标-{mode}.docx").write_bytes(document)
    print(f"PASS {mode}: exported DOCX XML", flush=True)


def seed_demo(client, mode, output, open_project=None):
    names = {"technical": "技术标", "business": "商务标", "full": "整本投标"}
    name = f"演示项目 · {names[mode]}（合成）"
    if open_project is not None:
        project = open_project(name)
    else:
        client.headers.pop("X-Project-Id", None)
        project = client.post("/projects/create", {"name": name})
        client.headers["X-Project-Id"] = project["id"]
    client.post("/technical-plan/import-tender-document", [client.upload(f"合成招标-{mode}.docx", fixture(mode))])
    client.post("/technical-plan/save-generation-config", {"outlineMode": MODES[mode]})
    parts = []
    if mode == "full":
        parts.append({"title": "目录", "content_mode": "directory-generate"})
    if mode != "technical":
        parts.append({"title": BUSINESS, "content_mode": "manual-fill"})
    if mode != "business":
        parts.append({"title": TECH, "content_mode": "ai-generate"})
    if mode != "technical":
        parts.append({"title": RULES, "content_mode": "manual-fill"})
    state = client.post("/technical-plan/save-outline", {"project_name": PROJECT, "outline": parts})
    if mode != "business":
        section = next(node for node in leaves(state["outlineData"]["outline"]) if node["title"] == TECH)
        client.post("/technical-plan/save-section-content", {"nodeId": section["id"], "content": (
            "<!-- milobid:section-html-v1 -->\n<p>本方案为软件测试合成演示。巡检班组每日安排两轮巡检，逐项记录检查结果。"
            "班组在30日内形成完整巡检记录，交付时由样例园区现场核对。</p>"
            "<table><thead><tr><th>任务</th><th>频次</th></tr></thead><tbody><tr><td>现场巡检</td><td>每日两次</td></tr></tbody></table>"
        )})
    if mode != "technical":
        client.post("/tasks/start-bid-template-extraction")
        client.poll("demo business template extraction", lambda state: state.get("bidTemplateExists"))
        for _ in range(15):
            try:
                review = client.post("/technical-plan/get-business-fill-review")
                values = []
                for field in review["units"]:
                    sample = CONFIRMED if "投标人" in field.get("name", "") else "按合成招标要求提交巡检记录并现场验收"
                    values.append({"key": field["key"], "value": sample})
                check(values, "demo business template has no fillable fields")
                client.post("/technical-plan/save-business-fill-review", {"values": values})
                break
            except Failed as exc:
                if "TASK_RUNNING" not in str(exc):
                    raise
                time.sleep(.6)
        else:
            raise Failed("demo business template completion did not release the task")
    client.post("/technical-plan/update-step", {"step": "content-edit"})
    exported = client.post("/export/word")
    check(exported.get("success") and exported.get("assetId"), f"{mode} demo Word export failed")
    document = client.request("GET", f"/assets/{exported['assetId']}/download")
    (output / f"演示投标-{mode}.docx").write_bytes(document)
    print(f"PASS {mode}: browsable demo {project['id']}", flush=True)
    return project


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--base", required=True)
    parser.add_argument("--password-file", type=Path, required=True)
    parser.add_argument("--env-test", type=Path, default=Path(".env.test"))
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--case", choices=("all", *MODES), default="all")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--parse-only", action="store_true")
    mode.add_argument("--seed-demos", action="store_true")
    args = parser.parse_args()
    model = None if args.parse_only or args.seed_demos else load_model(args.env_test)
    args.output.mkdir(mode=0o700, exist_ok=True)
    client = Client(args.base, args.password_file.read_text().strip())
    if model is not None:
        client.post("/config/save-text", model)
        client.post("/auto-confirmation/set-enabled", {"enabled": False})
    cases = MODES if args.case == "all" else {args.case: MODES[args.case]}
    for mode in cases:
        if args.seed_demos:
            seed_demo(client, mode, args.output)
        else:
            run_mode(client, mode, args.output, args.parse_only)
    client.post("/auth/logout")


if __name__ == "__main__":
    try:
        main()
    except (Failed, OSError, ValueError, KeyError, TypeError) as exc:
        print(f"FAIL {exc if isinstance(exc, Failed) else type(exc).__name__}", flush=True)
        raise SystemExit(1) from None
