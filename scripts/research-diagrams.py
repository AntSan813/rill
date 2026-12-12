#!/usr/bin/env python3
"""Generate private research figures as editable Excalidraw and local SVG.

Write to staging and compare with the vault before replacing manual edits.
Render PNGs with scripts/render-diagrams.mjs. No providers or network calls.
"""
import argparse
import html
import json
from pathlib import Path

INK, MUTED, LINE = "#182c3c", "#536779", "#b7c5d0"
BLUE, PALE, WARM, GREEN = "#275e82", "#edf3f8", "#faf3e5", "#edf5f1"
WIDTH, HEIGHT = 1560, 1000


class Figure:
    def __init__(self, number, title, subtitle, version="0.1.1"):
        self.elements, self.svg = [], []
        self.text(48, 28, f"FINALFM  /  PRIVATE RESEARCH  /  {number}  /  v{version}", 14, BLUE)
        self.text(48, 72, title, 38)
        self.text(48, 132, subtitle, 18, MUTED)

    def element(self, kind, x, y, w, h, color=INK, fill="transparent"):
        e = dict(id=f"r{len(self.elements):07d}", type=kind, x=x, y=y,
                 width=w, height=h, angle=0, strokeColor=color,
                 backgroundColor=fill, fillStyle="solid", strokeWidth=1.5,
                 strokeStyle="solid", roughness=0, opacity=100, groupIds=[],
                 frameId=None, roundness=None, seed=200+len(self.elements),
                 version=1, versionNonce=200+len(self.elements), isDeleted=False,
                 boundElements=None, updated=1791072000000, link=None, locked=False)
        self.elements.append(e)
        return e

    def text(self, x, y, value, size=18, color=INK, owner=None):
        lines = value.splitlines()
        e = self.element("text", x, y, max(map(len, lines))*size*.62, len(lines)*size*1.3, color)
        e.update(text=value, originalText=value, fontSize=size, fontFamily=2,
                 textAlign="left", verticalAlign="top", containerId=None,
                 autoResize=True, lineHeight=1.3)
        attr = f' data-owner="{owner}"' if owner else ""
        for i, line in enumerate(lines):
            self.svg.append(f'<text x="{x}" y="{y+size+i*size*1.3}" font-size="{size}" fill="{color}"{attr}>{html.escape(line)}</text>')
        return e

    def card(self, x, y, label, title, body, fill=PALE, w=432, h=164):
        begin = len(self.elements)
        e = self.element("rectangle", x, y, w, h, LINE, fill)
        self.svg.append(f'<rect id="{e["id"]}" data-card="true" x="{x}" y="{y}" width="{w}" height="{h}" fill="{fill}" stroke="{LINE}"/>')
        self.text(x+22, y+15, label, 12, BLUE, e["id"])
        self.text(x+22, y+42, title, 25, INK, e["id"])
        self.text(x+22, y+84, body, 18, MUTED, e["id"])
        for child in self.elements[begin:]:
            child["groupIds"] = ["group-"+e["id"]]
        return e

    def link(self, start, end, source="right", target="left", via=()):
        ports = {"left": (0, .5), "right": (1, .5), "top": (.5, 0), "bottom": (.5, 1)}
        def point(e, port):
            a, b = ports[port]
            return [e["x"]+e["width"]*a + (8 if a == 1 else -8 if a == 0 else 0),
                    e["y"]+e["height"]*b + (8 if b == 1 else -8 if b == 0 else 0)]
        a, b = point(start, source), point(end, target)
        points = [a, *via, b]
        e = self.element("arrow", *a, max(p[0] for p in points)-min(p[0] for p in points),
                         max(p[1] for p in points)-min(p[1] for p in points), BLUE)
        e.update(points=[[p[0]-a[0], p[1]-a[1]] for p in points], lastCommittedPoint=None,
                 startBinding={"elementId": start["id"], "focus": 0, "gap": 8, "fixedPoint": ports[source]},
                 endBinding={"elementId": end["id"], "focus": 0, "gap": 8, "fixedPoint": ports[target]},
                 startArrowhead=None, endArrowhead="arrow", elbowed=False)
        for obj in [start, end]:
            obj["boundElements"] = (obj["boundElements"] or [])+[{"id": e["id"], "type": "arrow"}]
        path = "M"+" L".join(f"{p[0]},{p[1]}" for p in points)
        self.svg.append(f'<path d="{path}" fill="none" stroke="{BLUE}" stroke-width="2" marker-end="url(#arrow)"/>')

    def footer(self, main, sub):
        self.text(48, 902, main, 18)
        self.text(48, 941, sub, 15, MUTED)

    def save(self, root, name, description):
        root.mkdir(parents=True, exist_ok=True)
        (root/"previews").mkdir(exist_ok=True)
        scene = dict(type="excalidraw", version=2, source="https://excalidraw.com",
                     elements=self.elements, appState={"viewBackgroundColor": "#ffffff", "gridSize": None}, files={})
        index = "\n\n".join(f'{e["text"]} ^{e["id"]}' for e in self.elements if e["type"] == "text")
        md = "---\nexcalidraw-plugin: parsed\ntags: [excalidraw, finalfm, research, private]\ndiagram-status: research-proposal\nexcalidraw-export-transparent: false\nexcalidraw-export-dark: false\nexcalidraw-export-padding: 24\n---\n\n# Excalidraw Data\n\n## Text Elements\n"+index+"\n\n%%\n## Drawing\n```json\n"+json.dumps(scene, ensure_ascii=False, indent=2)+"\n```\n%%\n"
        (root/f"{name}.excalidraw.md").write_text(md)
        svg = f'<svg xmlns="http://www.w3.org/2000/svg" width="{WIDTH}" height="{HEIGHT}" viewBox="0 0 {WIDTH} {HEIGHT}" role="img"><title>{html.escape(name)}</title><desc>{html.escape(description)}</desc><defs><marker id="arrow" markerWidth="9" markerHeight="8" refX="8" refY="4" orient="auto"><path d="M0,0 L8,4 L0,8" fill="none" stroke="{BLUE}" stroke-width="1.5"/></marker></defs><rect width="{WIDTH}" height="{HEIGHT}" fill="#ffffff"/><g font-family="Arial,Helvetica,sans-serif">'+"".join(self.svg)+"</g></svg>\n"
        (root/"previews"/f"{name}.svg").write_text(svg)
        print(f"Generated {name}: {len(self.elements)} editable elements")


def program(root):
    f = Figure("PROGRAM / FIGURE 1", "Four research questions, one listening experience", "Dependencies describe information flow. Each candidate must improve its own baseline before adoption.")
    a = f.card(48, 214, "WP04  /  ACQUISITION", "Can we obtain useful evidence?", "Owned connections, source health and exact report revisions\nRequired schedules first; adaptive requests are experimental", w=656)
    b = f.card(856, 214, "WP01  /  STORY IDENTITY", "What actually changed?", "Event association, attributable claims and material changes\nCorroboration preserves evidence without inventing freshness", w=656)
    c = f.card(856, 484, "WP03  /  GROUNDED PUBLICATION", "Can we explain it faithfully?", "Evidence, talking points and revision-specific review\nCreator writing joins an immutable publication boundary", GREEN, w=656)
    d = f.card(48, 484, "WP02  /  LISTENER SCHEDULING", "What should this listener hear next?", "Owner scope, delivered coverage and hard priorities\nReady guest, fresh stories, unheard backlog, then waiting", GREEN, w=656)
    f.link(a, b); f.link(b, c, "bottom", "top"); f.link(c, d, "left", "right")
    f.text(48, 725, "SHARED CONTRACTS", 13, BLUE)
    f.text(48, 760, "Access scope  ·  Immutable history  ·  Observable decisions  ·  Complete cost accounting", 24)
    f.text(48, 816, "Frozen inputs → competent baseline → isolated candidate → error analysis → adopt, revise or reject", 21, MUTED)
    f.footer("First beta: deterministic listening + versioned creator publication. Richer algorithms remain experiments.", "PRIVATE DESIGN SERIES  /  NO NEW EMPIRICAL RESULTS  /  FIGURE IS A PROPOSED INFORMATION FLOW")
    f.save(root, "Research program", "Four private whitepapers connect evidence, meaningful change, grounded publication and listener scheduling.")


def stories(root):
    f = Figure("WP01 / FIGURE 1", "Preserve evidence without manufacturing a development", "An event match and a meaningful change are separate judgments; uncertainty must remain visible.")
    a = f.card(48, 214, "INPUT", "Report revision", "Exact text and source origin\nPublication and acquisition times\nAccess scope and supporting passages")
    b = f.card(564, 214, "EVENT ASSOCIATION", "Same event?", "Actor, action, object, time, place\nNew event → separate story\nUncertain → retain for review")
    c = f.card(1080, 214, "ATTRIBUTABLE CHANGE", "Meaningfully different?", "Add, revise, retract or contradict\nCompare supported claims\nDo not count reprints as witnesses")
    u = f.card(48, 510, "UNCERTAIN ASSOCIATION", "Retain for review", "Record the unresolved decision\nNo forced merge or fake certainty\nLater corrections preserve lineage", WARM)
    e = f.card(564, 510, "CORROBORATION / COPY EDIT", "Evidence only", "Evidence revision may advance\nDevelopment does not advance\nNo renewed freshness", PALE)
    d = f.card(1080, 510, "ACCEPTED MATERIAL CHANGE", "New development", "Evidence + development advance\nRecord changed claims and reason\nPrior publications stay immutable", GREEN)
    f.link(a, b); f.link(b, c)
    f.text(1007, 266, "MATCH", 12, BLUE)
    f.link(b, u, "bottom", "top", [[780, 438], [264, 438]])
    f.link(c, e, "bottom", "top", [[1296, 466], [780, 466]])
    f.link(c, d, "bottom", "top")
    f.text(48, 730, "ILLUSTRATIVE VERSION HISTORY", 13, BLUE)
    f.text(48, 770, "Initial report\nEvidence 1 / Development 1", 23)
    f.text(564, 770, "Same announcement, more sources\nEvidence 2 / Development 1", 23)
    f.text(1080, 770, "Launch date corrected\nEvidence 3 / Development 2", 23)
    f.footer("A style edit changes wording. A development changes what is worth explaining.", "PROPOSED METHOD  /  ILLUSTRATIVE CASES, NOT MEASURED RESULTS  /  SEE WP01 FOR BASELINES AND EVALUATION")
    f.save(root, "WP01 Evidence and development", "Separate uncertain event association, corroboration and meaningful changes; keep evidence and development versions distinct.")


def scheduling(root):
    f = Figure("WP02 / FIGURE 1", "Choose the next story, then report readiness honestly", "Entry: explicit Play or an authorized story boundary. The active story is never interrupted by an arrival.", version="0.1.2")
    f.card(48, 195, "HARD ELIGIBILITY", "Owner pool + listener coverage + current session authority", "Check access, publication, withdrawals and backlog policy before ranking. Pause, stop or replacement revokes continuation.", w=1464, h=134)
    tiers = f.card(48, 422, "FIRST NONEMPTY PRIORITY CLASS", "Eligible next item", "1  Ready private guest for requester\n\n2  Fresh relevant story / development\n\n3  Older unheard story\n\nStable tie breaks within each class", w=432, h=318)
    decision = f.card(564, 476, "BOUNDARY DECISION", "Selected item + readiness", "Production delay ≠ exhaustion\nNo automatic replay to fill airtime\nPrepare current + at most one next", WARM)
    ready = f.card(1080, 374, "SELECTED AND READY", "Ready to play", "Start playback; Resume if blocked", GREEN, h=124)
    prep = f.card(1080, 552, "SELECTED, MEDIA NOT READY", "Preparing", "Wait or surface a production failure", WARM, h=124)
    wait = f.card(1080, 730, "NO ELIGIBLE UNHEARD ITEM", "We’ll be back", "Healthy reporting; no pending work\nWake only the still-active session", PALE, h=148)
    f.link(tiers, decision)
    f.link(decision, ready); f.link(decision, prep)
    f.link(decision, wait, "bottom", "left", [[780, 804]])
    f.footer("Outages, pending work and passed unheard items need distinct states; none proves the listener is caught up.", "PLANNED BEHAVIOR  /  CURRENT RUNTIME STILL REPLAYS AFTER EXHAUSTION  /  TRACE TESTS PRECEDE LEARNED RANKING")
    f.save(root, "WP02 Listener scheduling", "Priority ordering, preparing versus caught-up, active-session authority and honest source failure states.")


def dialogue(root):
    f = Figure("WP03 / FIGURE 1", "Publish one reviewed version; preserve its spoken record", "Two entrances: evidence-led generation, or an owner-authored original entering at the private draft.")
    a = f.card(48, 214, "EVIDENCE", "Freeze the brief", "Permitted report versions + passages\nDates, disagreements and unknowns\nSeparate assertion from verified fact")
    b = f.card(564, 214, "EXPLANATION", "Plan the talking points", "Material change + minimum context\nEach factual point has support\nCommentary stays identifiable")
    c = f.card(1080, 214, "PRIVATE WORKSPACE", "Write or edit a draft", "Generated script or owner original\nLinked authored story + references\nJobs cannot overwrite owner edits", WARM)
    d = f.card(1080, 520, "REVISION-SPECIFIC REVIEW", "Check support and omissions", "Exact passages, dates and attribution\nUnknowns and unresolved issues\nMaterial edits invalidate review", WARM)
    e = f.card(564, 520, "ATOMIC PUBLICATION", "Pin the approved version", "Story + script + audience scope\nCast and recording identity\nLater edits create a new revision", GREEN)
    g = f.card(48, 520, "SHARED, ON-DEMAND SPEECH", "Audio and transcript agree", "Reuse only the exact valid recording\nPreserve earlier publications\nUnspoken typo edits need no speech", GREEN)
    f.link(a, b); f.link(b, c); f.link(c, d, "bottom", "top"); f.link(d, e, "left", "right"); f.link(e, g, "left", "right")
    f.text(48, 758, "PUBLICATION CONTRACT ≠ A CLAIM OF FACTUAL PERFECTION", 13, BLUE)
    f.text(48, 797, "Human evidence review measures grounding. Real listening review measures pacing, clarity and naturalness.", 21, MUTED)
    f.footer("Requested guests stay private. Wider publication needs a separately reviewed, authorized shareable version.", "PROPOSED PIPELINE  /  BETA CAN USE THE CURRENT GENERATOR WITH NEW REVISION AND PUBLICATION BOUNDARIES")
    f.save(root, "WP03 Grounded publication", "Grounded generation and creator authorship meet at a reviewed immutable publication; audio and transcript share one version.")


def acquisition(root):
    f = Figure("WP04 / FIGURE 1", "Useful evidence begins with a dependable acquisition contract", "A maintained catalog makes sources discoverable. An owned connection controls scope and cadence.")
    a = f.card(48, 214, "DISCOVERY", "Catalog template", "Coverage, language and sample\nSource health and known limits\nNo private credentials in templates")
    b = f.card(564, 214, "CREATOR CONFIGURATION", "Owned connection", "Scope, credentials and request ID\nIndependent promised schedule\nVersioned edits and bounded tests")
    c = f.card(1080, 214, "REQUIRED WORK", "Due connection checks", "Honor the configured cadence\nDo not consume slower clocks\nFailures have explicit outcomes")
    gate = f.card(1080, 520, "ADMISSION AND ACQUISITION", "Fetch compatible work once", "Access + rate + budget constraints\nShare only compatible identities\nBound time, bytes and retries", WARM)
    evidence = f.card(564, 520, "EXTRACT AND PRESERVE", "Versioned reports", "Exact text, provenance and times\nExtraction status; unknown stays so\nDiscard superseded config results", GREEN)
    adaptive = f.card(48, 520, "OPTIONAL RESEARCH POLICY", "Allocate extra checks", "Expected distinct useful evidence\nCoverage floors + uncertain estimates\nNever displace promised schedules", WARM)
    f.link(a, b); f.link(b, c); f.link(c, gate, "bottom", "top"); f.link(gate, evidence, "left", "right")
    f.link(evidence, adaptive, "left", "right")
    f.link(adaptive, gate, "bottom", "bottom", [[264, 777], [1296, 777]])
    f.text(534, 789, "Extra requests only within the agreed envelope", 18, MUTED)
    f.footer("Use independently labeled developments to evaluate yield; upstream model predictions are not ground truth.", "PROPOSED EXTENSION  /  RSS + FIXED INDEPENDENT SCHEDULES ARE THE CURRENT BASELINE  /  NO UNIVERSAL ACCESS PROMISE")
    f.save(root, "WP04 Acquisition policy", "Required schedules and optional research allocation meet at a scoped acquisition gate with immutable report versions.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    for draw in [program, stories, scheduling, dialogue, acquisition]:
        draw(args.output)
