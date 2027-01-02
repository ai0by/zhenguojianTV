#!/usr/bin/env python3
"""真果鉴TV站源巡检（脚本版，只报告不改池）。

与 AI 巡检对齐的口径：
- 远程加密池解密；全部直连地址不跟随跳转探活（非只前2条），
  跳池外新域名族=换址信号，子域名与池内同名时映射补全候选族
  （野果 22e8d4/as/blue/www/api.bqjduioa.cc），随机轮换子域名只列实测到的
  （热浪 egbmtvtu.cc）。
- 发布页结构化解析（不裸抓域名，避免广告/模板域名误报）：
  91/热浪回家的路 SSR 标签（最新/永久）、51 official 入口卡+apiBase、
  野果 official 最新/永久+弹窗国内地址、2048 site-settings 明文 JSON、
  黄豆 hdaisp AES-GCM 清单解密、黄果剧场发布页登记域名+线路标签、
  奶香香/桃花弹窗播放/图片域名替换、
  macrep 最新公告日期、91麻豆7000入口。通用发布页只取 href 且滤广告，
  连续两轮出现才报。
- 播放/封面 host 抽样：MacCMS 源抽最新条目详情的 playlist/封面域名，
  与 domain_rewrites + 上次状态对比。
- 候选接口路径验证：playlet 源 POST exploreList、51 /ranks/hot/、
  MacCMS ac=list，其余根路径；报告里带验证状态。
- 黑桃等全组主线全探；全灭=异常，部分失败单列 partial。
- 状态 source_check_state.json，只报差异；signals_all 恒列当前全部信号
  （含已报过的），new_signals 才是本轮新出现。HATCH_HOOK_DRY_RUN=1 时
  不写状态（dry_run 不消费检测）。
- 存活性+播放链路：每源抽最新条目验目录→详情→播放地址可取（MacCMS/playlet 全链路，
  其余源目录/详情抽样，红果网页播放页抽样）；状态与上次 diff，只报变更。
- 只报告不改池，候选等用户大陆实测批准。
- 报告含 pool/address_list：每源当前池首（反代模板另给首条直连）+
  候选新地址全局编号，每日照贴，无变化也贴。
"""
from __future__ import annotations

import base64
import concurrent.futures
import gzip
import hashlib
import hmac
import uuid
import html as htmlmod
import json
import os
import re
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path
from urllib.parse import urlparse

BASE = Path(__file__).resolve().parent
# 本地副本在 hidden_files/（REPO=repo-enc-check）；入仓版在仓库 scripts/（REPO=仓库根，GitHub workflow 用）
REPO = BASE.parent if (BASE.parent / "config" / "source_mirrors.json").exists() else BASE / "repo-enc-check"
sys.path.insert(0, str(BASE / "pylibs"))
sys.path.insert(0, str(REPO / "scripts"))

STATE_PATH = BASE / "source_check_state.json"
REPORT_PATH = BASE / "source_check_report.json"
DRY = os.environ.get("HATCH_HOOK_DRY_RUN") == "1"

POOL_URLS = [
    "https://cdn.jsdelivr.net/gh/ai0by/zhenguojianTV@main/config/source_mirrors.json",
    "https://raw.githubusercontent.com/ai0by/zhenguojianTV/main/config/source_mirrors.json",
]
REWRITES_URL = "https://cdn.jsdelivr.net/gh/ai0by/zhenguojianTV@main/config/domain_rewrites.json"
SETTINGS_2048 = "https://mdaiapi.2346dv1m.work/api/v1/site-settings?productId=1"

PUBLISH_PAGES = {
    "senlin": "https://senlinzy5.com/index.php/macrep.html",
    "zy155": "https://155zy.com/index.php/macrep.html",
    "shayu": "http://www.shayuzy1.com/index.php/macrep.html",
    "taohua": "https://thzy.me/",
    "naixx": "https://naixxzy.com/",
    "91md": "https://www.7000.me/",
    "51duanju": "https://51djweb.com/official/",
    "huangguo-video": "https://huangguo-publish.com/",
    "huangguoai": "https://hgai65.com/",
    "91dj": "https://91dj1.com/home-road/",
    "huangdou": "https://hdaisp.com/",
    "yeguo": "https://yeguodj.com/official/",
    "2048ai": "https://2048ai.vip/homeward",
    "relang": "https://relang66.com/home-road/",
    "huangju": "https://huangju.net/home",
    "modu": "https://www.mdzyapi.com/gonggao/",
    "heitao": "https://zy.heitaodj.com/index.php/label/help.html",
    "jinguo": "https://jinguoduanju.app/",
    "xigua": "https://dythshdn.cc/",
}
MACREP_SOURCES = {"senlin", "zy155", "shayu"}
PLAYLET_SOURCES = {"yeguo", "relang", "91dj"}
# 媒体 host 抽样的 MacCMS 接口基址（池首常为反代/图片域，不能直接用）
MEDIA_BASES = {
    "senlin": "https://senlinzy5.com", "zy155": "https://155zy.com",
    "naixx": "https://naixxzy.com", "changzhang": "https://www.changzhang.tv",
    "heitao": "https://zy.heitaodj.com", "modu": "https://www.mdzyapi.com",
    "taohua": "https://thzy.me", "91md": "http://www.9191md.me",
    "shayu": "http://www.shayuzy1.com",
}
MEDIA_FALLBACK = {"zy155": ["https://www.155api.com", "https://155api.com"],
                  "senlin": ["https://slapibf.com"], "changzhang": ["https://api.changzhang.tv"]}
UA = {"User-Agent": "Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 Chrome/120 Mobile Safari/537.36",
      "Accept-Language": "zh-CN,zh;q=0.9"}
DOMAIN_RE = re.compile(
    r"(?<![\w.-])((?:[a-z0-9-]+\.)+(?:com|net|org|cc|me|vip|top|app|io|xyz|co|bar|cyou|ai|pw|site|work|dev))(?![\w.-])", re.I)
# 广告/模板/统计/社交域名：通用抓取时过滤（结构化解析本就不取这些）
AD_HOSTS = {
    "bossv8.com", "macv10mb.com", "www.iqmbg.com", "iqmbg.com", "jxjkjqlmnx.com",
    "ldddh.com", "ppxzs.com", "jp98.vip", "ckzyjpg.top", "98jpg1.vip", "jp98jpg5.bar",
    "t.me", "telegram.me", "x.com", "www.youtube.com", "www.tiktok.com", "gmail.com",
    "schema.org", "www.w3.org", "fonts.googleapis.com", "www.googletagmanager.com",
    "www.google-analytics.com", "static.cloudflareinsights.com", "cdn.jsdelivr.net",
    "fastly.jsdelivr.net", "gcore.jsdelivr.net", "cdn.statically.io", "gitlab.com",
    "github.com", "raw.githubusercontent.com", "example.com", "godaddy.com",
    "www.godaddy.com", "yandex.me", "dns.alidns.com", "www.feifeicms.org",
    "www.seacms.net", "www.zanpiancms.com", "v.qq.com", "www.iqiyi.com",
}
AD_SUFFIX = (".js", ".css", ".png", ".jpg", ".gif", ".svg", ".ico", ".json", ".m3u8", ".ts", ".app")


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a, **k):
        return None


OPENER = urllib.request.build_opener(NoRedirect)


def fetch(url, timeout=12, limit=800_000, method="GET", data=None, headers=None):
    """(status, location, body, error)。不跟随跳转；IncompleteRead 保留 partial 正文。"""
    h = dict(UA)
    if headers:
        h.update(headers)
    req = urllib.request.Request(url, headers=h, method=method, data=data)
    try:
        with OPENER.open(req, timeout=timeout) as r:
            return r.status, r.headers.get("Location"), r.read(limit), None
    except urllib.error.HTTPError as e:
        try:
            body = e.read(limit)
        except Exception as ex:  # IncompleteRead 等
            body = getattr(ex, "partial", b"") or b""
        return e.code, e.headers.get("Location") if e.headers else None, body, None
    except Exception as e:  # noqa: BLE001
        partial = getattr(e, "partial", b"") or b""
        return None, None, partial, f"{type(e).__name__}: {e}"[:160]


def fetch_page(url, timeout=25):
    """发布页用 curl：chunked 截断时 urllib 丢正文（91/热浪 SSR），curl 能拿到。跟随跳转。"""
    try:
        r = subprocess.run(
            ["curl", "-sSL", "--max-time", str(timeout), "-A", UA["User-Agent"],
             "-w", "\n__HTTP__%{http_code} %{url_effective}", url],
            capture_output=True, timeout=timeout + 10)
        out = r.stdout
        m = re.search(rb"\n__HTTP__(\d{3}) (\S+)\s*$", out)
        status, final = (int(m.group(1)), m.group(2).decode()) if m else (None, url)
        body = out[:m.start()] if m else out
        err = None if status else (
            f"curl exit={r.returncode} " +
            (r.stderr.decode("utf-8", "ignore").strip()[:240] or "no response"))
        return status or None, final, body, err
    except Exception as e:  # noqa: BLE001
        s, loc, body, err = fetch(url, timeout=timeout)
        return s, loc or url, body, err or str(e)[:160]


def host_of(url):
    try:
        return (urlparse(url if "://" in str(url) else "https://" + str(url)).hostname or "").lower()
    except Exception:
        return ""


def family(host):
    parts = host.split(".")
    return ".".join(parts[-2:]) if len(parts) >= 2 else host


# 重点大源：公告/macrep 深解析 + 播放/封面 host 族比对 + 封面验活，明细置顶醒目
DEEP_SOURCES = ("taohua", "shayu", "zy155", "naixx")


def media_family(host):
    """媒体域名族：去掉纯数字子域与标签内数字，thjpg27.cyou/thjpg26.cyou 同族，
    2612.sysl2026.com 与 2603.sysl2026.com 同族；thm3u8 与 tjm3u8 不同族。"""
    labels = [re.sub(r"\d+", "", x) for x in host.lower().split(".")]
    labels = [x for x in labels if x]
    return ".".join(labels[-2:]) if len(labels) >= 2 else ".".join(labels)


# 已知媒体域名族种子（2027-01-02 采样核定；新族出现即报变更）。
# 桃花 tjm3u8.cc 故意不入种子：新播放族待用户确认后由改写表/池覆盖即自动已知。
KNOWN_MEDIA_FAMILIES = {
    "senlin": {"slp.top", "senlin.com"},
    "zy155": {"p.com", "vp.com"},
    "naixx": {"guzwiayz.com", "vostrely.com", "bfkjnwevjvnxx.com", "nxxzyimg.com", "tsbfnxx.com"},
    "changzhang": {"czzyplay.com"},
    "heitao": {"djqiepian.app"},
    "modu": {"mdzypic.com", "modujx.com"},
    "taohua": {"thjpg.cyou", "thm3u8.org", "thm3u8.co", "aits.vip", "aimu.vip", "thts.top"},
    "91md": {"cdn.com"},
    "shayu": {"shayu.top", "sysl.com", "shayuv.com", "kd-pic.com"},
}


def load_pool():
    import source_mirrors_crypto as crypto
    last_err = None
    for url in POOL_URLS:
        status, _l, body, err = fetch(url, timeout=20)
        if status == 200 and body:
            try:
                doc = crypto.decrypt_document(json.loads(body.decode("utf-8")))
                return doc.get("sources", {}), int(doc.get("revision") or 0)
            except Exception as e:  # noqa: BLE001
                last_err = str(e)
        else:
            last_err = err or f"HTTP {status}"
    doc = crypto.load_document(REPO / "config" / "source_mirrors.json")
    print(f"warn: remote pool failed ({last_err}), using local clone", file=sys.stderr)
    return doc.get("sources", {}), int(doc.get("revision") or 0)


def rewrite_rules():
    # domain_rewrites.json 已加密（与镜像池同信封、不同 secret，见 Go
    # provider_domain_rewrites.go）；读不到规则会让已知 host 集合为空、误报/漏报。
    def rules_of(raw):
        doc = json.loads(raw)
        if isinstance(doc, dict) and doc.get("data"):
            import domain_rewrites_crypto as crypto
            doc = crypto.decrypt_document(doc)
        if not isinstance(doc, dict):
            return []
        if isinstance(doc.get("rules"), list):
            return doc["rules"]
        # 覆盖数组模型：合成 hostTo 条目供已知 host 比对（无 from）。
        out = []
        for source, hosts in (doc.get("sources") or {}).items():
            for kind in ("play", "cover"):
                for entry in (hosts or {}).get(kind) or []:
                    host = str(entry).split("://")[-1].split("/")[0].lower()
                    out.append({"source": source, "kind": kind, "hostTo": host})
        return out
    status, _l, body, _e = fetch(REWRITES_URL, timeout=15)
    if status == 200 and body:
        try:
            return rules_of(body.decode("utf-8"))
        except Exception:
            pass
    try:
        return rules_of((REPO / "config/domain_rewrites.json").read_text())
    except Exception:
        return []


# ---------- 全池探活 + 跳转族 ----------
def probe_pool(sources):
    pool_hosts = {host_of(u) for urls in sources.values() for u in urls if "{url}" not in u}
    jobs = [(name, u) for name, urls in sorted(sources.items())
            for u in urls if "{url}" not in u]

    def run(job):
        name, url = job
        status, loc, _b, err = fetch(url.rstrip("/") + "/", timeout=10, limit=4096)
        if status is None or status >= 500:  # 瞬断重试一次，防黑桃式误报
            time.sleep(1)
            status, loc, _b, err = fetch(url.rstrip("/") + "/", timeout=15, limit=4096)
        return name, {"url": url, "status": status, "location": loc, "error": err}

    results = {}
    with concurrent.futures.ThreadPoolExecutor(max_workers=16) as ex:
        for name, row in ex.map(run, jobs):
            results.setdefault(name, []).append(row)

    anomalies, partial, redirects = {}, {}, {}
    for name, rows in results.items():
        alive = [r for r in rows if r["status"] is not None]
        dead = [r for r in rows if r["status"] is None]
        if rows and not alive:
            anomalies[name] = rows
        elif dead:
            partial[name] = {"dead": [r["url"] for r in dead],
                             "dead_detail": dead,
                             "alive": len(alive), "total": len(rows)}
        for r in rows:
            if r["location"]:
                h = host_of(r["location"])
                if h and h not in pool_hosts:
                    redirects.setdefault(name, []).append(
                        {"from": r["url"], "to": r["location"], "host": h, "family": family(h)})
    return anomalies, partial, redirects, results


def redirect_candidates(sources, redirects):
    """跳转族候选：实测到的 host 必列；子域名与池内同名时映射补全整族。"""
    out = []
    for name, rows in redirects.items():
        fams = {}
        for r in rows:
            fams.setdefault(r["family"], set()).add(r["host"])
        pool_subs = {}
        for u in sources.get(name, []):
            h = host_of(u)
            if h and "." in h:
                pool_subs.setdefault(family(h), set()).add(h[: -len(family(h)) - 1])
        for fam, hosts in fams.items():
            cand = set(hosts)
            observed_subs = {h[: -len(fam) - 1] for h in hosts if h.endswith("." + fam)}
            # 有同名子域名迁移证据（如野果22e8d4/as）才映射池内其余子域名+api
            for subs in pool_subs.values():
                if observed_subs & subs:
                    cand |= {f"{s}.{fam}" for s in subs if s and s != "www"}
                    cand.add(f"www.{fam}")
                    cand.add(f"api.{fam}")
            for h in sorted(cand):
                out.append({"source": name, "kind": "redirect_family", "host": h,
                            "url": f"https://{h}/", "family": fam,
                            "observed": h in hosts})
    return out


# ---------- 发布页结构化解析 ----------
def clean_text(raw):
    t = raw.replace("\\u002f", "/").replace("\\/", "/")
    t = htmlmod.unescape(t)
    return re.sub(r"<[^>]+>", " ", t)


def entry(source, kind, label, url=None, host=None, frm=None, to=None, **extra):
    h = host or host_of(url or to or "")
    return {"source": source, "kind": kind, "label": label,
            "url": url or (f"https://{h}/" if h else None), "host": h,
            "from": frm, "to": to, **extra}


def parse_homeroad(source, text):
    """91/热浪/野果 SSR：data-export-address + 最新/永久标签上下文。"""
    out, seen = [], set()
    flat = clean_text(text)
    for label, pat in [
        ("latest", r"(?:最新地址|最新入口)[^\w]{0,12}(?:NEW\s*)?(https?://[a-z0-9.-]+\.[a-z]{2,})"),
        ("permanent", r"永久(?:入口|地址)[^\w]{0,12}(?:永久\s*)?(https?://[a-z0-9.-]+\.[a-z]{2,})"),
        ("latest", r"最新地址[：:]\s*(https?://[a-z0-9.-]+\.[a-z]{2,})"),
        ("permanent", r"永久入口[：:]\s*(https?://[a-z0-9.-]+\.[a-z]{2,})"),
    ]:
        for m in re.finditer(pat, flat, re.I):
            u = m.group(1).rstrip("/")
            if (label, u) not in seen:
                seen.add((label, u))
                out.append(entry(source, "publish_" + label, label, url=u + "/"))
    for m in re.finditer(r'data-export-address="(https?://[^"]+)"', text):
        u = m.group(1)
        h = host_of(u)
        if h and h not in AD_HOSTS and not any(e["host"] == h for e in out):
            out.append(entry(source, "publish_export", "export", url=u))
    return out


def parse_51(text):
    out = []
    for m in re.finditer(r'hg-official-entry__card[^>]*href="(https?://[^"]+)"', text):
        out.append(entry("51duanju", "publish_latest", "official_card", url=m.group(1)))
    flat = clean_text(text)
    for label, pat in [("backup", r"备用入口\s*([a-z0-9.-]+\.[a-z]{2,})"),
                       ("publish", r"地址发布入口\s*(https?://[a-z0-9.-]+\.[a-z]{2,})")]:
        for m in re.finditer(pat, flat, re.I):
            v = m.group(1)
            out.append(entry("51duanju", "publish_" + label, label,
                             url=v if v.startswith("http") else f"https://{v}/"))
    m = re.search(r'__cloudfrontCompat=\{[^}]*"apiBase"\s*:\s*"(https?://[^"]+)"', text)
    if m:
        out.append(entry("51duanju", "publish_api_base", "apiBase", url=m.group(1) + "/"))
    m = re.search(r'"imageOrigin"\s*:\s*"(https?://[^"]+)"', text)
    if m:
        out.append(entry("51duanju", "publish_image", "imageOrigin", url=m.group(1) + "/"))
    # 去重保序
    seen, ded = set(), []
    for e in out:
        k=(e["kind"],e["host"])
        if k not in seen:
            seen.add(k); ded.append(e)
    return ded


def parse_yeguo(text):
    out = parse_homeroad("yeguo", text)
    flat = clean_text(text)
    # 弹窗「最新地址（国内能看）」后的第一个 href
    norm = (text.replace("\\u002F", "/").replace("\\u002f", "/")
            .replace("\\u003C", "<").replace("\\u003E", ">").replace('\\"', '"'))
    m = re.search(r"最新地址（国内能看）(.{0,600})", norm, re.S)
    if m:
        h = re.search(r'href="(https?://[a-z0-9.-]+\.[a-z]{2,})', m.group(1))
        if h and not any(e["host"] == host_of(h.group(1)) for e in out):
            out.append(entry("yeguo", "publish_popup", "popup_domestic", url=h.group(1) + "/"))
    return out


def parse_huangguo_video(text):
    """黄果剧场发布页 huangguo-publish.com：登记域名+线路标签（国内直连/国内备用/主站）。

    条目由脚本渲染，原始文本里域名与标签相邻出现；扫 href 与裸域名，
    在前后文窗口里找标签。发布页自身、邮箱、Telegram、/app 下载链不算线路。
    TLD 不限（.world/.store/.fit/.video 不在 DOMAIN_RE 白名单里）。
    """
    labels = [("publish_domestic", "国内直连", ("国内直连",)),
              ("publish_backup", "国内备用", ("国内备用", "备用线路", "备用")),
              ("publish_main", "主站", ("主站", "海外"))]
    found = {}  # host -> (kind, label, url)
    for m in re.finditer(r"(?:href=[\"']\s*)?(https?://)?((?:[a-z0-9-]+\.)+[a-z]{2,})(/[^\s\"'<>]*)?",
                         text, re.I):
        host = m.group(2).lower()
        if host in AD_HOSTS or host == "huangguo-publish.com" or host.endswith(AD_SUFFIX):
            continue
        if "huangguo" not in host:
            continue
        path = m.group(3) or ""
        if path.startswith("/app"):
            continue
        # 标签取离域名最近的一处（原始窗口，不去标签以免偏移错位）；
        # 同 host 多次出现保留标签距离最近的那次，避免相邻条目标签串扰。
        lo = max(0, m.start() - 200)
        window = text[lo:m.end() + 200]
        center = m.start() - lo
        kind, label, best = "publish_latest", "发布页登记", None
        for k, lab, keys in labels:
            for key in keys:
                for km in re.finditer(re.escape(key), window):
                    dist = abs(km.start() - center)
                    if best is None or dist < best:
                        kind, label, best = k, lab, dist
        prev = found.get(host)
        score = (-(best if best is not None else 9999), path in ("", "/"))
        if prev is None or score > prev[0]:
            found[host] = (score, kind, label)
    return [entry("huangguo-video", kind, label, url=f"https://{host}/")
            for host, (_s, kind, label) in sorted(found.items())]


def parse_naixx(text):
    out, flat = [], clean_text(text)
    for kind, label, pat in [
        ("play_replace", "播放域名", r"播放域名[：:]\s*([a-z0-9.-]+\.[a-z]{2,})\s*替换为\s*([a-z0-9.-]+\.[a-z]{2,})"),
        ("cover_replace", "图片域名", r"图片域名[：:]\s*([a-z0-9.-]+\.[a-z]{2,})\s*替换为\s*([a-z0-9.-]+\.[a-z]{2,})"),
    ]:
        m = re.search(pat, flat, re.I)
        if m:
            out.append(entry("naixx", kind, label, frm=m.group(1).lower(), to=m.group(2).lower()))
    # 现行域名（无「替换为」写法时也抓）：公告换现行域而未写迁移对时不漏
    for kind, label, pat in [
        ("cover_current", "公告现行图片域名", r"(?:正在使用(?:的)?图片域名|图片域名)[：:]\s*([a-z0-9.-]+\.[a-z]{2,})(?![a-z0-9]|\s*替换)"),
        ("play_current", "公告现行播放域名", r"(?:正在使用(?:的)?播放域名|播放域名)[：:]\s*([a-z0-9.-]+\.[a-z]{2,})(?![a-z0-9]|\s*替换)"),
    ]:
        m = re.search(pat, flat, re.I)
        if m and not any(e["host"] == m.group(1).lower() for e in out):
            out.append(entry("naixx", kind, label, host=m.group(1).lower()))
    return out


def parse_taohua(text):
    out, flat = [], clean_text(text)
    m = re.search(r"正在使用(?:的)?图片域名[：:]\s*([a-z0-9.-]+\.[a-z]{2,})", flat, re.I)
    if m:
        out.append(entry("taohua", "cover_current", "公告现行图片域名", host=m.group(1).lower()))
    m = re.search(r'TP_IMG\s*=\s*"https?://([^/"]+)', text)
    if m and not any(e["host"] == m.group(1).lower() for e in out):
        out.append(entry("taohua", "cover_current", "公告现行图片域名(TP_IMG)", host=m.group(1).lower()))
    # 移动屏蔽名单：名单含池内/封面链在用域名时必须报（2027-01 thjpg26 及更早全屏蔽）
    blocked = set()
    for m in re.finditer(r"已被移动屏蔽(?:的)?图片域名[：:]?\s*([^。；;]{0,600})", flat):
        window = re.split(r"正在使用|现行|✅", m.group(1))[0]
        blocked |= {d.lower() for d in DOMAIN_RE.findall(window)}
    blocked -= {e["host"] for e in out if e["kind"] == "cover_current"}
    if blocked:
        out.append(entry("taohua", "cover_blocked", "公告移动屏蔽名单",
                         host=sorted(blocked)[0], hosts=sorted(blocked)))
    for m in re.finditer(r"旧\s*([a-z0-9.-]+\.[a-z]{2,})\s*→\s*新\s*([a-z0-9.-]+\.[a-z]{2,})", flat, re.I):
        out.append(entry("taohua", "play_replace", "播放域名", frm=m.group(1).lower(), to=m.group(2).lower()))
    return out


def parse_macrep(source, text):
    dates = sorted(set(re.findall(r"20\d\d-\d\d-\d\d", text)))
    hosts = sorted({d.lower() for d in DOMAIN_RE.findall(text)
                    if d.lower() not in AD_HOSTS and not d.lower().endswith(AD_SUFFIX)})
    # 最新公告段域名：最新日期首次出现到下一个日期之间（历史迁移对不重复报）
    latest_hosts = []
    if dates:
        flat = clean_text(text)
        i = flat.find(dates[-1])
        if i >= 0:
            seg = flat[i:i + 4000]
            nxt = re.search(r"20\d\d-\d\d-\d\d", seg[len(dates[-1]):])
            if nxt:
                seg = seg[:len(dates[-1]) + nxt.start()]
            latest_hosts = sorted({d.lower() for d in DOMAIN_RE.findall(seg)
                                   if d.lower() not in AD_HOSTS
                                   and not d.lower().endswith(AD_SUFFIX)})
    return {"latest_date": dates[-1] if dates else None, "dates": dates[-5:],
            "hosts": hosts, "latest_hosts": latest_hosts}


def parse_2048():
    status, _l, body, err = fetch_page(SETTINGS_2048, timeout=20)
    out, meta = [], {"status": status, "error": err}
    if status == 200 and body:
        try:
            doc = json.loads(body.decode("utf-8"))
            cfg_raw = (doc.get("data") or {}).get("site.homeward.config", "")
            cfg = json.loads(cfg_raw) if isinstance(cfg_raw, str) else cfg_raw
            meta["updated_at"] = cfg.get("updatedAt")
            for key, val in cfg.items():
                vals = val if isinstance(val, list) else [val]
                for v in vals:
                    if isinstance(v, str) and "://" in v and host_of(v) not in AD_HOSTS:
                        out.append(entry("2048ai", "publish_settings", key, url=v.rstrip("/") + "/"))
        except Exception as e:  # noqa: BLE001
            meta["error"] = str(e)[:160]
    return out, meta


def parse_huangdou(text):
    """hdaisp 页面脚本含 FILE_SOURCES + KEY_HEX，拉 d.txt AES-GCM 解密域名清单。"""
    meta = {"status": None, "error": None, "domains": []}
    key_m = re.search(r'KEY_HEX\s*=\s*"([0-9a-fA-F]{64})"', text)
    srcs = re.findall(r'"(https?://[^"]+/d\.txt[^"]*)"', text)
    if not key_m or not srcs:
        meta["error"] = "page script missing KEY_HEX/FILE_SOURCES"
        return [], meta
    try:
        from cryptography.hazmat.primitives.ciphers.aead import AESGCM
    except Exception as e:  # noqa: BLE001
        meta["error"] = f"cryptography unavailable: {e}"
        return [], meta
    key = bytes.fromhex(key_m.group(1))  # 页面公开下发，非秘密；不写入报告
    for url in srcs[:4]:
        status, _l, body, err = fetch(url, timeout=15)
        if status != 200 or not body:
            meta["error"] = err or f"HTTP {status} {url}"
            continue
        try:
            raw = base64.b64decode(body.strip())
            plain = AESGCM(key).decrypt(raw[:12], raw[12:], None).decode("utf-8")
            domains = sorted({d.lower() for d in DOMAIN_RE.findall(plain)} - AD_HOSTS)
            meta.update(status=200, error=None, domains=domains, source_url=url)
            return [entry("huangdou", "publish_decrypted", "AES清单", host=d) for d in domains], meta
        except Exception as e:  # noqa: BLE001
            meta["error"] = f"decrypt failed: {e}"[:160]
    return [], meta


def generic_href_hosts(text):
    hosts = set()
    for m in re.finditer(r'href=["\'](https?://[^"\']+)', text, re.I):
        h = host_of(m.group(1))
        if h and h not in AD_HOSTS and not h.endswith(AD_SUFFIX):
            hosts.add(h)
    return sorted(hosts)


def publish_structured():
    """返回 (pages_status, structured_entries, macrep_info, generic_hosts)"""
    def run(item):
        name, url = item
        status, final, body, err = fetch_page(url)
        return name, url, status, final, body.decode("utf-8", "ignore"), err

    pages, entries, macrep, generic = {}, [], {}, {}
    with concurrent.futures.ThreadPoolExecutor(max_workers=6) as ex:
        rows = list(ex.map(run, PUBLISH_PAGES.items()))
    for name, url, status, final, text, err in rows:
        pages[name] = {"url": url, "status": status, "final": final,
                       "bytes": len(text), "error": err}
        if not text:
            if name == "huangguo-video":
                pages[name]["publish_parse"] = {
                    "status": status, "error": err, "entries": 0, "hosts": [],
                    "degraded": True,
                    "note": f"发布页抓取失败 status={status} error={err}，本轮不判定登记域名增减"}
            continue
        if name in MACREP_SOURCES:
            macrep[name] = parse_macrep(name, text)
        elif name in ("91dj", "relang"):
            entries += parse_homeroad(name, text)
        elif name == "yeguo":
            entries += parse_yeguo(text)
        elif name == "51duanju":
            entries += parse_51(text)
        elif name == "naixx":
            entries += parse_naixx(text)
        elif name == "taohua":
            entries += parse_taohua(text)
        elif name == "huangdou":
            ents, meta = parse_huangdou(text)
            entries += ents
            pages[name]["huangdou_decrypt"] = {k: v for k, v in meta.items()}
        elif name == "huangguo-video":
            # 发布页可能被 Cloudflare 403（服务器 IP）：抓取失败/解析为空只记
            # 降级原因，不产出条目、更不据此判定登记域名消失。
            ents = parse_huangguo_video(text) if status == 200 else []
            entries += ents
            pages[name]["publish_parse"] = {
                "status": status, "error": err, "entries": len(ents),
                "hosts": sorted(e["host"] for e in ents),
                "degraded": not ents,
                "note": None if ents else
                        f"发布页抓取/解析失败 status={status} error={err}，本轮不判定登记域名增减"}
        elif name == "2048ai":
            pass  # 走 site-settings 接口，见下
        else:
            generic[name] = generic_href_hosts(text)
    ents, meta = parse_2048()
    entries += ents
    ded = {}
    for e in entries:
        k = (e["source"], e["kind"], e["host"], e.get("from"))
        if k not in ded or (e["url"] or "").startswith("https://"):
            ded[k] = e
    entries = list(ded.values())
    pages["2048ai"]["site_settings"] = meta
    return pages, entries, macrep, generic


# ---------- 媒体 host 抽样 ----------
def media_hosts():
    def run(item):
        name, base = item
        status, _l, body, err = fetch_page(base + "/api.php/provide/vod/?ac=list&pg=1", timeout=15)
        for alt in MEDIA_FALLBACK.get(name, []):
            try:
                if json.loads(body.decode("utf-8")).get("list"):
                    break
            except Exception:
                pass
            base = alt
            status, _l, body, err = fetch_page(base + "/api.php/provide/vod/?ac=list&pg=1", timeout=15)
        info = {"base": base, "status": status, "error": err, "cover_hosts": [], "play_hosts": []}
        try:
            row = json.loads(body.decode("utf-8"))["list"][0]
        except Exception:
            return name, info
        pic = row.get("vod_pic") or ""
        if host_of(pic):
            info["cover_hosts"] = [host_of(pic)]
            info["cover_url"] = pic
        vid = row.get("vod_id")
        if vid is not None:
            s2, _l2, b2, e2 = fetch_page(f"{base}/api.php/provide/vod/?ac=detail&ids={vid}", timeout=15)
            info["detail_status"] = s2
            try:
                play = json.loads(b2.decode("utf-8"))["list"][0].get("vod_play_url") or ""
                info["play_hosts"] = sorted({host_of(u) for u in re.findall(r"https?://[^\s$#]+", play)} - {""})[:5]
                pic2 = json.loads(b2.decode("utf-8"))["list"][0].get("vod_pic") or ""
                if host_of(pic2) and host_of(pic2) not in info["cover_hosts"]:
                    info["cover_hosts"].append(host_of(pic2))
                if pic2 and not info.get("cover_url"):
                    info["cover_url"] = pic2
            except Exception:
                info["error"] = e2
        if name in DEEP_SOURCES and info.get("cover_url"):
            cs, _cl, _cb, ce = fetch(info["cover_url"], timeout=12, limit=1024)
            info["cover_status"] = cs
            info["cover_error"] = ce
        return name, info

    with concurrent.futures.ThreadPoolExecutor(max_workers=6) as ex:
        return dict(ex.map(run, MEDIA_BASES.items()))



# ---------- 存活性 + 播放地址获取检测 ----------
# 域名活着≠能播：红果曾域名可达但签名算法变更拿不到播放地址。
# 每源抽最新条目走 目录→详情→播放地址 三段，任一段断即 degraded/down，
# 与上次状态 diff，只报变更（health_changes），全量在 health_all。
MAC_CMS_SOURCES = {"senlin", "zy155", "naixx", "changzhang", "heitao", "modu",
                   "modu-r18", "taohua", "91md", "shayu"}  # 其余 MacCMS 为 HTML 解析源，只探目录
MAC_CMS_BASES = {**MEDIA_BASES,
                 "modu-r18": "http://www.mdzyapi.com",
                 "huaguo": "https://www.zywest263.com", "wangguo": "https://www.duanju2.com",
                 "faguo": "https://www.xzyx168.com", "wuguo": "https://www.duanju55.com",
                 "mxdm": "https://www.dcc3.com", "jcydm": "https://www.jcydm1.com"}
# 目录抽样接口（能解析出条目即 catalog ok；详情/播放无通用口径记 skip）
CATALOG_PROBES = {
    "giri": "https://m3u8.girigirilove.com/api.php/Vod/get_list?page=1&limit=1",
    "sorani": "https://api.sorani.cc/sorani-cms/api/video?page=1&size=1",
    "2048ai": "https://mdaiapi.2346dv1m.work/api/v1/site-settings?productId=1",
    "jinguo": "https://jinguoduanju.app/api/v1/dramas?page=1",
    "huangju": "https://huangju.net/",
    "51duanju": "https://51djweb.com/official/",
    "hema": "https://www.kuaikaw.cn/",
    "ezdmw": "https://www.ezdmw.org/",
    "huangdou": "https://hdaisp.com/",
    "huangguo-video": "https://huangguo.video/",
    "huangguoai": "https://hgai65.com/",
    "xigua": "https://xiguadj.co/",
    "cloudfront": "https://huangguo.video/",
    "huaguo": "https://www.zywest263.com/", "wangguo": "https://www.duanju2.com/",
    "faguo": "https://www.xzyx168.com/", "wuguo": "https://www.duanju55.com/",
    "mxdm": "https://www.dcc3.com/", "jcydm": "https://www.jcydm1.com/",
}
KNOWN_SOURCES = (MAC_CMS_SOURCES | PLAYLET_SOURCES | set(CATALOG_PROBES) | {"hongguo"})


def _stage(ok, detail=""):
    return {"ok": ok, "detail": str(detail)[:300]}


def _attempt(mirror, stage, ok, status=None, error=None, detail=""):
    """单镜像单段尝试记录：down/degraded 时逐镜像失败原因靠它进 stdout。"""
    return {"mirror": mirror, "stage": stage, "ok": ok, "status": status,
            "error": str(error)[:300] if error else None,
            "detail": str(detail)[:300]}


def _health_result(stages, attempts):
    return {"stages": stages, "attempts": attempts,
            "mirror_failures": [a for a in attempts if a["ok"] is False]}


def _play_url_ok(url, referer=""):
    """播放地址可取：m3u8 拉首字节验 #EXTM3U，其余状态 200/206/302。"""
    if not url or not url.startswith("http"):
        return False, "no play url"
    status, loc, body, err = fetch(url, timeout=12, limit=8192,
                                   headers={"Referer": referer} if referer else None)
    if status in (200, 206):
        if ".m3u8" in url.split("?")[0] and b"#EXTM3U" not in body[:64]:
            return False, f"playlist not m3u8 http{status}"
        return True, host_of(url)
    if status in (301, 302, 307, 308) and loc:
        return _play_url_ok(loc, referer)
    return False, err or f"http{status}"


def _health_maccms(name, sources):
    bases = []
    for u in [MAC_CMS_BASES.get(name)] + [x for x in sources.get(name, []) if "{url}" not in x]:
        if u and u.rstrip("/") not in bases:
            bases.append(u.rstrip("/"))
    last, attempts = "no base", []
    for base in bases[:4]:
        status, final, body, err = fetch_page(base + "/api.php/provide/vod/?ac=list&pg=1", timeout=15)
        try:
            row = json.loads(body.decode("utf-8"))["list"][0]
            vid = row["vod_id"]
        except Exception as e:  # noqa: BLE001
            last = err or f"catalog http{status} parse:{type(e).__name__}:{e}"
            attempts.append(_attempt(base, "catalog", False, status, err or last,
                                     f"final={final} bytes={len(body)}"))
            continue
        attempts.append(_attempt(base, "catalog", True, status, None, f"vod_id={vid}"))
        s2, final2, b2, e2 = fetch_page(f"{base}/api.php/provide/vod/?ac=detail&ids={vid}", timeout=15)
        try:
            detail = json.loads(b2.decode("utf-8"))["list"][0]
            play = detail.get("vod_play_url") or ""
        except Exception as e:  # noqa: BLE001
            why = e2 or f"http{s2} parse:{type(e).__name__}:{e}"
            attempts.append(_attempt(base, "detail", False, s2, why,
                                     f"final={final2} bytes={len(b2)}"))
            return _health_result({"catalog": _stage(True, base),
                                   "detail": _stage(False, why),
                                   "play": _stage(False, "detail failed")}, attempts)
        attempts.append(_attempt(base, "detail", True, s2, None, f"vod_id={vid}"))
        urls = re.findall(r"https?://[^\s$#]+", play)
        if not urls:
            attempts.append(_attempt(base, "play", False, None,
                                     "detail has no play url", f"vod_id={vid}"))
            return _health_result({"catalog": _stage(True, base),
                                   "detail": _stage(True, vid),
                                   "play": _stage(False, "detail has no play url")}, attempts)
        ok, why = _play_url_ok(urls[0], base + "/")
        attempts.append(_attempt(urls[0], "play", ok, None, None if ok else why, why))
        return _health_result({"catalog": _stage(True, base),
                               "detail": _stage(True, vid),
                               "play": _stage(ok, why)}, attempts)
    return _health_result({"catalog": _stage(False, last),
                           "detail": _stage(False, "catalog failed"),
                           "play": _stage(False, "catalog failed")}, attempts)


def _playlet_post(base, route, values):
    # 线路形态不一：有的 /api/... 有的 /api.php/api/...，404 时换另一形态
    try:
        return _playlet_post_once(base, route, values)
    except Exception:
        alt = "/api.php" + route if route.startswith("/api/") else route
        if alt == route:
            raise
        return _playlet_post_once(base, alt, values)


def _playlet_post_once(base, route, values):
    form = {"bundleId": "com.pwa.mater", "version": "1.3.2", "oauth_type": "web",
            "language": "zh", "via": "pwa", **values}
    r = subprocess.run(
        ["curl", "-s", "--max-time", "25", "-X", "POST",
         "-d", urllib.parse.urlencode(form),
         "-H", "Content-Type: application/x-www-form-urlencoded",
         "-H", f"Origin: {base}", "-H", f"Referer: {base}/",
         "-w", "\n__HTTP__%{http_code}", base + route],
        capture_output=True, timeout=35)
    m = re.search(rb"\n__HTTP__(\d{3})\s*$", r.stdout)
    status = int(m.group(1)) if m else None
    body = r.stdout[:m.start()] if m else r.stdout
    if status != 200:
        raise ValueError(f"http{status}")
    doc = json.loads(body.decode("utf-8"))
    data = doc.get("data")
    if isinstance(data, str) and data:  # AES-128-CBC 信封（provider_playlet.go 同口径）
        from cryptography.hazmat.primitives.ciphers import Cipher, algorithms, modes
        raw = base64.b64decode(data)
        dec = Cipher(algorithms.AES(b"2acf7e91e9864673"),
                     modes.CBC(b"1c29882d3ddfcfd6")).decryptor()
        plain = dec.update(raw) + dec.finalize()
        plain = plain[: -plain[-1]] if plain else plain
        data = json.loads(plain.decode("utf-8"))
    if isinstance(data, dict) and "status" in data and "data" in data:
        if data.get("status") != 1:
            raise ValueError(f"api status={data.get('status')} {data.get('msg','')}"[:120])
        data = data["data"]
    return status, data


def _health_playlet(name, sources):
    bases = [u.rstrip("/") for u in sources.get(name, []) if "{url}" not in u][:4]
    last, attempts = "no base", []
    for base in bases:
        try:
            _s, data = _playlet_post(base, "/api/theater/exploreList", {"page": "1", "limit": "1"})
            rows = data.get("list") or data.get("data") or []
            if isinstance(rows, dict):
                rows = rows.get("list") or []
            row = rows[0]
            vid = row.get("video_id") or row.get("id")
        except Exception as e:  # noqa: BLE001
            last = f"catalog {type(e).__name__}: {e}"[:300]
            attempts.append(_attempt(base, "catalog", False, None, last,
                                     "POST /api/theater/exploreList"))
            continue
        attempts.append(_attempt(base, "catalog", True, _s, None, f"video_id={vid}"))
        try:
            _s, detail = _playlet_post(base, "/api/playlet/detail", {"id": str(vid)})
            eps = detail.get("episodes") or []
            ep_id = eps[0].get("id")
        except Exception as e:  # noqa: BLE001
            attempts.append(_attempt(base, "detail", False, None, e, "POST /api/playlet/detail"))
            return _health_result({"catalog": _stage(True, base),
                                   "detail": _stage(False, e),
                                   "play": _stage(False, "detail failed")}, attempts)
        attempts.append(_attempt(base, "detail", True, _s, None, f"episode_id={ep_id}"))
        try:
            _s, play = _playlet_post(base, "/api/playlet/play",
                                     {"video_id": str(vid), "episode_id": str(ep_id)})
            url = play.get("video_url") or play.get("video_url_h265") or ""
        except Exception as e:  # noqa: BLE001
            attempts.append(_attempt(base, "play", False, None, e, "POST /api/playlet/play"))
            return _health_result({"catalog": _stage(True, base),
                                   "detail": _stage(True, vid),
                                   "play": _stage(False, e)}, attempts)
        ok, why = _play_url_ok(url, base + "/")
        attempts.append(_attempt(url or base, "play", ok, _s, None if ok else why, why))
        return _health_result({"catalog": _stage(True, base),
                               "detail": _stage(True, vid),
                               "play": _stage(ok, why)}, attempts)
    return _health_result({"catalog": _stage(False, last),
                           "detail": _stage(False, "catalog failed"),
                           "play": _stage(False, "catalog failed")}, attempts)


def _health_hongguo(sources):
    # App 取流签名在 Go 侧（medusa/helios）Python 不复刻；网页链路抽样：
    # 首页 series_id -> 详情页 -> fallback-play-info 取播放地址。
    base = "https://hongguoduanju.com"
    attempts = []
    status, final, body, err = fetch_page(base + "/", timeout=20)
    text = body.decode("utf-8", "ignore")
    ids = re.findall(r"series_id=(\d{15,})", text)
    if status != 200 or not ids:
        why = err or f"http{status} no series_id in homepage bytes={len(body)}"
        attempts.append(_attempt(base + "/", "catalog", False, status, why, f"final={final}"))
        return _health_result({"catalog": _stage(False, why),
                               "detail": _stage(False, "catalog failed"),
                               "play": _stage(False, "catalog failed")}, attempts)
    series = ids[0]
    attempts.append(_attempt(base + "/", "catalog", True, status, None, f"series_id={series}"))
    s2, final2, b2, e2 = fetch_page(f"{base}/detail?series_id={series}", timeout=20)
    if s2 != 200:
        why = e2 or f"http{s2}"
        attempts.append(_attempt(f"{base}/detail?series_id={series}", "detail", False, s2, why,
                                 f"final={final2} bytes={len(b2)}"))
        return _health_result({"catalog": _stage(True, series),
                               "detail": _stage(False, why),
                               "play": _stage(False, "detail failed")}, attempts)
    attempts.append(_attempt(f"{base}/detail?series_id={series}", "detail", True, s2, None,
                             f"bytes={len(b2)}"))
    cand = [i for i in dict.fromkeys(re.findall(r"\d{19}", b2.decode("utf-8", "ignore")))
            if i != series][:3]
    if not cand:
        attempts.append(_attempt(base + "/detail", "play", False, s2,
                                 "detail page has no episode item_id", f"series_id={series}"))
    for vid in cand:
        # 红果播放接口偶发403/空main_url：同一集3次退避重试（1s/2s/4s）再判异常
        for _try in range(4):
            if _try:
                time.sleep(2 ** (_try - 1))
            st, _l3, b3, e3 = fetch(base + "/api/video/protected/fallback-play-info",
                                      timeout=15, method="POST",
                                      data=json.dumps({"item_id": vid}).encode(),
                                      headers={"Content-Type": "application/json",
                                               "Referer": base + "/"})
            try:
                _doc = json.loads(b3.decode("utf-8"))
                if st == 200 and _doc.get("main_url"):
                    break
            except Exception:
                pass
            attempts.append(_attempt(base + "/api/video/protected/fallback-play-info", "play",
                                     False, st, e3 or f"http{st} no main_url retry={_try}",
                                     f"item_id={vid} try={_try + 1}/4 bytes={len(b3)}"))
        try:
            doc = json.loads(b3.decode("utf-8"))
            main_url = doc.get("main_url") or ""
            resp_keys = ",".join(sorted(doc)[:8]) if isinstance(doc, dict) else type(doc).__name__
        except Exception as e:  # noqa: BLE001
            main_url, resp_keys = "", f"parse:{type(e).__name__}"
        if st == 200 and main_url:
            ok, why = _play_url_ok(main_url, base + "/")
            attempts.append(_attempt(main_url, "play", ok, st, None if ok else why,
                                     f"item_id={vid} {why}"))
            return _health_result({"catalog": _stage(True, series),
                                   "detail": _stage(True, vid),
                                   "play": _stage(ok, why)}, attempts)
        attempts.append(_attempt(base + "/api/video/protected/fallback-play-info", "play",
                                 False, st, e3 or f"http{st} no main_url",
                                 f"item_id={vid} resp_keys={resp_keys} bytes={len(b3)} final"))
    return _health_result({"catalog": _stage(True, series),
                           "detail": _stage(True, series),
                           "play": _stage(False, "fallback-play-info no main_url (sign/algorithm changed?)")},
                          attempts)


CATALOG_MIRRORS = {"ezdmw": ["https://www.ezdmw.org/", "https://m.ezdmw.org/", "https://ezdmw.org/"]}


def _health_catalog_only(name, sources):
    urls = CATALOG_MIRRORS.get(name) or ([CATALOG_PROBES[name]] if name in CATALOG_PROBES else
           [u for u in sources.get(name, []) if "{url}" not in u][:3])
    # 池内其余镜像也逐个试（down 时要能列每镜像失败原因，不能只报探针一条）
    for u in sources.get(name, []):
        if "{url}" not in u and u not in urls:
            urls.append(u)
    attempts = []
    if not urls:
        attempts.append(_attempt("", "catalog", False, None, "no probe url"))
        return _health_result({"catalog": _stage(False, "no probe url"),
                               "detail": _stage(False, "catalog failed"),
                               "play": _stage(False, "catalog failed")}, attempts)
    last = "no probe"
    for url in urls:
        for attempt_no in range(2):  # 瞬断重试，每次都记录
            status, final, body, err = fetch_page(url, timeout=15)
            ok = status == 200 and len(body) > 100
            why = None if ok else (err or f"http{status} bytes={len(body)}")
            attempts.append(_attempt(url, "catalog", ok, status, why,
                                     f"try={attempt_no + 1} final={final} bytes={len(body)}"))
            if ok:
                return _health_result({"catalog": _stage(True, url),
                                       "detail": _stage(False, "未提取到详情"),
                                       "play": _stage(False, "未提取到播放地址")}, attempts)
            last = f"{url} {why}"
    return _health_result({"catalog": _stage(False, last),
                           "detail": _stage(False, "catalog failed"),
                           "play": _stage(False, "catalog failed")}, attempts)


# ---------- 仅目录源补全：详情+播放抽检 ----------
# 2026-12-30 核实：51/黄果AI 按集取流接口、禁果设备注册、河马 chapterVideoVo、
# 黄豆加密签名接口、黄剧 slug-id、青空 play 接口、花果等 MacCMS HTML 路由均可真测，
# 不再标无法模拟。真无法模拟的只剩 cloudfront（旧版匿名登录参数错误、前端协议已变，
# App 侧同样走旧协议）：去掉其播放测试，目录通即标绿，不计异常。
NO_PLAY_TEST = {"cloudfront": "旧版匿名登录协议已变无法模拟，去掉播放测试"}

def _json_get(url, attempts, stage, headers=None):
    status, final, body, err = fetch(url, timeout=15, headers=headers) if headers else fetch_page(url, timeout=15)
    try:
        doc = json.loads(body.decode("utf-8"))
    except Exception as e:
        attempts.append(_attempt(url, stage, False, status, err or f"http{status} parse:{type(e).__name__}", f"final={final} bytes={len(body)}"))
        return None
    ok = status == 200
    attempts.append(_attempt(url, stage, ok, status, None if ok else f"http{status}", f"bytes={len(body)}"))
    return doc if ok else None

def _curl_json(url, attempts, stage, method="GET", payload=None, headers=None):
    """curl 版 JSON 请求：部分站 urllib POST 被断连（禁果/黄果AI），curl 可通。"""
    cmd = ["curl", "-sS", "--max-time", "20", "-A", UA["User-Agent"],
           "-H", "Accept: application/json, text/plain, */*",
           "-w", "\n__HTTP__%{http_code}"]
    for k, v in (headers or {}).items():
        cmd += ["-H", f"{k}: {v}"]
    if method == "POST":
        cmd += ["-X", "POST", "-H", "Content-Type: application/json",
                "-d", json.dumps(payload if payload is not None else {})]
    cmd.append(url)
    try:
        r = subprocess.run(cmd, capture_output=True, timeout=30)
        m = re.search(rb"\n__HTTP__(\d{3})\s*$", r.stdout)
        status = int(m.group(1)) if m else None
        body = r.stdout[:m.start()] if m else r.stdout
        doc = json.loads(body.decode("utf-8"))
    except Exception as e:
        attempts.append(_attempt(url, stage, False, None, f"{type(e).__name__}: {e}"[:200]))
        return None
    ok = status is not None and 200 <= status < 300
    attempts.append(_attempt(url, stage, ok, status, None if ok else f"http{status} {str(doc)[:120]}", f"bytes={len(body)}"))
    return doc if ok else None

def _find_first(obj, keys):
    if isinstance(obj, dict):
        for k in keys:
            if obj.get(k) not in (None, "", []):
                return obj[k]
        for v in obj.values():
            r = _find_first(v, keys)
            if r not in (None, "", []):
                return r
    elif isinstance(obj, list):
        for v in obj:
            r = _find_first(v, keys)
            if r not in (None, "", []):
                return r
    return None

def _rows(doc):
    if isinstance(doc, list):
        return doc
    if isinstance(doc, dict):
        for k in ("list", "items", "data", "rows", "records", "dramas", "videos", "episodes", "info"):
            v = doc.get(k)
            if isinstance(v, list) and v and isinstance(v[0], dict):
                return v
            if isinstance(v, dict):
                r = _rows(v)
                if r:
                    return r
    return []

def _find_play(obj):
    if isinstance(obj, str) and ".m3u8" in obj:
        return obj
    if isinstance(obj, dict):
        for k in ("videoUrl", "video_url", "playUrl", "main_url", "m3u8", "url", "address"):
            v = obj.get(k)
            if isinstance(v, str) and (".m3u8" in v or ".mp4" in v or v.startswith("/jpg") or v.startswith("/jpd")):
                return v
        for v in obj.values():
            r = _find_play(v)
            if r:
                return r
    if isinstance(obj, list):
        for v in obj:
            r = _find_play(v)
            if r:
                return r
    return None

def _finish(attempts, catalog, detail, play_url=None, referer="", play_detail=None):
    if not play_url:
        why = play_detail or "detail has no play url"
        attempts.append(_attempt("", "play", False, None, why))
        return _health_result({"catalog": _stage(True, catalog), "detail": _stage(True, detail),
                               "play": _stage(False, why)}, attempts)
    if play_url.startswith("/"):
        play_url = urllib.parse.urljoin(referer or catalog, play_url)
    # 部分站 m3u8 需浏览器 UA（黄果剧场 curl 默认 UA 被 CF 拦）：先常规验，失败用 fetch_page 复验
    ok, why = _play_url_ok(play_url, referer)
    if not ok and ".m3u8" in play_url:
        status, _f, body, _e = fetch_page(play_url, timeout=15)
        if status == 200 and b"#EXTM3U" in body[:64]:
            ok, why = True, host_of(play_url)
    if not ok:
        # curl 带 Referer 复验（部分 CDN 对 urllib 断连/403，curl 可通）
        try:
            cmd = ["curl", "-sS", "--max-time", "15", "-A", UA["User-Agent"],
                   "-w", "\n__HTTP__%{http_code}"]
            if referer:
                cmd += ["-H", f"Referer: {referer}"]
            cmd.append(play_url)
            r = subprocess.run(cmd, capture_output=True, timeout=25)
            m = re.search(rb"\n__HTTP__(\d{3})\s*$", r.stdout)
            status = int(m.group(1)) if m else None
            body = r.stdout[:m.start()] if m else r.stdout
            if status in (200, 206) and (".m3u8" not in play_url.split("?")[0] or b"#EXTM3U" in body[:64]):
                ok, why = True, host_of(play_url)
            elif status:
                why = f"{why}; curl http{status}"
        except Exception as e:
            why = f"{why}; curl {type(e).__name__}"
    attempts.append(_attempt(play_url, "play", ok, None, None if ok else why, why))
    return _health_result({"catalog": _stage(True, catalog), "detail": _stage(True, detail),
                           "play": _stage(ok, why)}, attempts)

def _hg_play(base, vid, attempts):
    """51/黄果AI 按集取流：①GET /api/videos/<id>/play ②POST .../episodes/1/playback。"""
    doc = _json_get(f"{base}/api/videos/{vid}/play?ep=1&playback_shell=1&page_texts=0",
                    attempts, "play", headers={"Referer": base + "/"})
    play = _find_play(doc) if doc else None
    if play:
        return play
    doc = _curl_json(f"{base}/api/videos/{vid}/episodes/1/playback", attempts, "play",
                     method="POST", payload={},
                     headers={"Referer": base + "/", "Origin": base})
    return _find_play(doc) if doc else None

def _health_hg(name, sources):
    attempts = []
    bases = [u.rstrip("/") for u in sources.get(name, []) if "{url}" not in u][:4]
    if name == "51duanju" and not bases:
        bases = ["https://dq8n1stgzdrm7.cloudfront.net"]
    for base in bases:
        cat_url = base + ("/ranks/hot/" if name == "51duanju" else "/")
        status, final, body, err = fetch_page(cat_url, timeout=15)
        text = body.decode("utf-8", "ignore")
        ids = [i for i in re.findall(r'data-track-id="(\d+)"', text) or re.findall(r'/video/(\d+)', text)]
        ok = status == 200 and bool(ids)
        attempts.append(_attempt(cat_url, "catalog", ok, status,
                                 None if ok else (err or f"http{status} no video id"),
                                 f"final={final} bytes={len(body)}"))
        if not ok:
            continue
        vid = ids[0]
        detail_url = f"{base}/video/{vid}/"
        s2, f2, b2, e2 = fetch_page(detail_url, timeout=15)
        dok = s2 == 200 and len(b2) > 100
        attempts.append(_attempt(detail_url, "detail", dok, s2,
                                 None if dok else (e2 or f"http{s2}"), f"bytes={len(b2)}"))
        if not dok:
            continue
        play = _hg_play(base, vid, attempts)
        return _finish(attempts, cat_url, vid, play, referer=detail_url,
                       play_detail="按集取流接口未返回播放地址")
    return None

def _health_huangguo_video(name, sources):
    attempts = []
    bases = [u.rstrip("/") for u in sources.get(name, []) if "{url}" not in u] or \
            ["https://huangguoai.world", "https://huangguo.video", "https://huangguoai.fit"]
    for base in bases[:3]:
        status, final, body, err = fetch_page(base + "/", timeout=15)
        text = body.decode("utf-8", "ignore")
        links = [l for l in dict.fromkeys(re.findall(r'href="(/video/[^"]+)"', text))]
        ok = status == 200 and bool(links)
        attempts.append(_attempt(base + "/", "catalog", ok, status,
                                 None if ok else (err or f"http{status} no video link"),
                                 f"final={final} bytes={len(body)}"))
        if not ok:
            continue
        detail_url = urllib.parse.urljoin(final or base + "/", links[0])
        s2, f2, b2, e2 = fetch_page(detail_url, timeout=15)
        t2 = b2.decode("utf-8", "ignore")
        hls = re.findall(r'data-hls="([^"]+)"', t2)
        dok = s2 == 200 and bool(hls)
        attempts.append(_attempt(detail_url, "detail", dok, s2,
                                 None if dok else (e2 or f"http{s2} no data-hls"),
                                 f"bytes={len(b2)}"))
        if not dok:
            continue
        return _finish(attempts, base + "/", detail_url,
                       urllib.parse.urljoin(f2 or detail_url, hls[0]), referer=detail_url)
    return None

def _aes_cbc(data, key, iv, encrypt=True):
    from cryptography.hazmat.primitives.ciphers import Cipher, algorithms, modes
    if encrypt:
        pad = 16 - len(data) % 16
        data = data + bytes([pad]) * pad
        c = Cipher(algorithms.AES(key), modes.CBC(iv)).encryptor()
        return c.update(data) + c.finalize()
    c = Cipher(algorithms.AES(key), modes.CBC(iv)).decryptor()
    plain = c.update(data) + c.finalize()
    return plain[:-plain[-1]]

def _health_huangdou(sources):
    # 黄豆加密签名接口（与 provider_huangdou.go 同口径）：AES-CBC+gzip+sign 头
    attempts = []
    platform = None
    try:
        src = (REPO / "native/core/provider_huangdou.go").read_text(encoding="utf-8")
        m = re.search(r'huangdouPlatformKey\s*=\s*"([^"]+)"', src)
        platform = m.group(1) if m else None
    except Exception:
        pass
    if not platform:
        return None
    hosts = [u.rstrip("/") for u in sources.get("huangdou", []) if "{url}" not in u][:4] or ["https://iwgsqufx.cc"]

    def call(host, path, data, stage):
        rid = str(uuid.uuid4())
        key = hmac.new(platform.encode(), bytes.fromhex(rid.replace("-", "")), hashlib.sha256).digest()
        sess = uuid.uuid4().hex
        plain = json.dumps({"token": "", "deviceId": sess, "data": data}).encode()
        iv = os.urandom(16)
        body = iv + _aes_cbc(gzip.compress(plain), key, iv)
        ts = str(int(time.time()))
        sign = hashlib.sha256(f"Dart|{sess}|{rid}|{ts}|{path}".encode()).hexdigest() + "-" + ts
        cmd = ["curl", "-sS", "--max-time", "20", "-X", "POST", "--data-binary", "@-",
               "-H", "Content-Type: application/octet-stream", "-H", "version: 2.0.0",
               "-H", "deviceType: web", "-H", f"requestId: {rid}", "-H", f"sessionId: {sess}",
               "-H", f"time: {ts}", "-H", f"sign: {sign}",
               "-H", f"Origin: {host}", "-H", f"Referer: {host}/home",
               "-w", "\n__HTTP__%{http_code}", host + "/api" + path]
        try:
            r = subprocess.run(cmd, input=body, capture_output=True, timeout=30)
            m = re.search(rb"\n__HTTP__(\d{3})\s*$", r.stdout)
            status = int(m.group(1)) if m else None
            blob = r.stdout[:m.start()] if m else r.stdout
            if blob[:1] == b"{":
                doc = json.loads(blob)
            else:
                plain2 = _aes_cbc(blob[16:], key, blob[:16], encrypt=False)
                if plain2[:2] == b"\x1f\x8b":
                    plain2 = gzip.decompress(plain2)
                doc = json.loads(plain2)
        except Exception as e:
            attempts.append(_attempt(host + "/api" + path, stage, False, None, f"{type(e).__name__}: {e}"[:200]))
            return None
        ok = status == 200 and isinstance(doc, dict) and doc.get("status") in ("y", None)
        attempts.append(_attempt(host + "/api" + path, stage, ok, status,
                                 None if ok else f"http{status} {str(doc)[:120]}"))
        return doc if ok else None

    for host in hosts:
        doc = call(host, "/drama/list", {"page": 1}, "catalog")
        rows = _rows(doc)
        if not rows:
            continue
        vid = str(rows[0].get("id") or "")
        if not vid:
            continue
        detail = call(host, "/drama/detail", {"id": vid}, "detail")
        if not detail:
            return _health_result({"catalog": _stage(True, host), "detail": _stage(False, "detail failed"),
                                   "play": _stage(False, "detail failed")}, attempts)
        play_doc = call(host, "/drama/play", {"id": vid, "seq": "1"}, "play")
        data = (play_doc or {}).get("data") or {}
        play = data.get("m3u8") or data.get("url") or data.get("play_url") or data.get("playUrl")
        if not play:
            lines = data.get("lines") or []
            if lines and isinstance(lines[0], dict):
                play = lines[0].get("url")
        if data.get("is_preview") in (True, "true", "1"):
            play = None
        return _finish(attempts, host, vid, play, referer=host + "/home",
                       play_detail="黄豆播放接口未返回正片地址（可能仅试看）")
    return None

def _health_hema(sources):
    attempts = []
    base = "https://www.kuaikaw.cn"
    status, final, body, err = fetch_page(base + "/browse/0", timeout=15)
    text = body.decode("utf-8", "ignore")
    ids = re.findall(r"/drama/(\d+)", text)
    ok = status == 200 and bool(ids)
    attempts.append(_attempt(base + "/browse/0", "catalog", ok, status,
                             None if ok else (err or f"http{status} no drama id"),
                             f"final={final} bytes={len(body)}"))
    if not ok:
        return None
    book = ids[0]
    s2, f2, b2, e2 = fetch_page(f"{base}/drama/{book}", timeout=15)
    t2 = b2.decode("utf-8", "ignore")
    m = re.search(r'id="__NEXT_DATA__"[^>]*>(.*?)</script>', t2, re.S)
    chapters = []
    if m:
        try:
            chapters = _find_first(json.loads(m.group(1)), ["chapterList"]) or []
        except Exception:
            chapters = []
    dok = s2 == 200 and bool(chapters)
    attempts.append(_attempt(f"{base}/drama/{book}", "detail", dok, s2,
                             None if dok else (e2 or f"http{s2} no chapterList"),
                             f"bytes={len(b2)} chapters={len(chapters)}"))
    if not dok:
        return _health_result({"catalog": _stage(True, base), "detail": _stage(False, "no chapterList"),
                               "play": _stage(False, "detail failed")}, attempts)
    play = None
    for ch in chapters[:5]:
        vo = (ch or {}).get("chapterVideoVo") or {}
        play = vo.get("mp4720p") or vo.get("mp4") or vo.get("m3u8")
        if play:
            break
    return _finish(attempts, base + "/browse/0", book, play, referer=base + "/",
                   play_detail="chapterList前5集无chapterVideoVo播放地址")

# MacCMS HTML 源路由（与 provider_maccms.go profiles 同口径）
MAC_HTML_PROFILES = {
    "huaguo": ("https://www.zywest263.com", "/zywtype/27.html", r"/zywview/\d+\.html", r"/zywplay/[^\"']+\.html"),
    "wangguo": ("https://www.duanju2.com", "/type/duanju.html", r"/vod/\d+\.html", r"/play/[^\"']+\.html"),
    "faguo": ("https://www.xzyx168.com", "/xzyxvt/duanjun.html", r"/xzyxvd/\d+\.html", r"/xzyxvp/[^\"']+\.html"),
    "wuguo": ("https://www.duanju55.com", "/index.php/vod/type/id/1.html",
              r"/index\.php/vod/detail/id/\d+\.html", r"/index\.php/vod/play/[^\"']+\.html"),
    "mxdm": ("https://www.dcc3.com", "/type/riman/", r"/detail/\d+/", r"/play/\d+-\d+-\d+/"),
    "jcydm": ("https://www.jcydm1.com", "/index.php/vod/type/id/21.html",
              r"/index\.php/vod/detail/id/\d+\.html", r"/index\.php/vod/play/[^\"']+\.html"),
    "ezdmw": ("https://www.ezdmw.org", "/", r"/(?:show|Index/show|Index/detail|Index/bangumi|Index/video|v)/\d+\.html",
              r"/(?:Index/bangumi|Index/video|v)/\d+\.html"),
}

def _health_mac_html(name, sources):
    base, list_path, detail_re, play_re = MAC_HTML_PROFILES[name]
    attempts = []
    bases = [base] + [u.rstrip("/") for u in sources.get(name, []) if "{url}" not in u]
    seen = set()
    for b in bases:
        if b in seen:
            continue
        seen.add(b)
        cat_url = b + list_path
        status, final, body, err = fetch_page(cat_url, timeout=15)
        text = body.decode("utf-8", "ignore")
        links = [urllib.parse.urljoin(final or cat_url, l)
                 for l in dict.fromkeys(re.findall(r'href=["\']([^"\']+)["\']', text))
                 if re.search(detail_re, urllib.parse.urlparse(l).path)]
        ok = status == 200 and bool(links)
        attempts.append(_attempt(cat_url, "catalog", ok, status,
                                 None if ok else (err or f"http{status} no detail link"),
                                 f"final={final} bytes={len(body)}"))
        if not ok:
            continue
        detail_url = links[0]
        s2, f2, b2, e2 = fetch_page(detail_url, timeout=15)
        t2 = b2.decode("utf-8", "ignore")
        dok = s2 == 200 and len(b2) > 100
        attempts.append(_attempt(detail_url, "detail", dok, s2,
                                 None if dok else (e2 or f"http{s2}"), f"bytes={len(b2)}"))
        if not dok:
            continue
        plays = re.findall(r'https?://[^\s"\'<>\\]+?\.(?:m3u8|mp4)(?:\?[^\s"\'<>\\]*)?', t2.replace("\\/", "/"))
        if plays:
            return _finish(attempts, cat_url, detail_url, plays[0].rstrip(","), referer=detail_url)
        plinks = [urllib.parse.urljoin(f2 or detail_url, l)
                  for l in dict.fromkeys(re.findall(r'href=["\']([^"\']+)["\']', t2))
                  if re.search(play_re, urllib.parse.urlparse(l).path)]
        for pl in plinks[:2]:
            s3, f3, b3, e3 = fetch_page(pl, timeout=15)
            t3 = b3.decode("utf-8", "ignore").replace("\\/", "/")
            attempts.append(_attempt(pl, "detail", s3 == 200, s3,
                                     None if s3 == 200 else (e3 or f"http{s3}"), f"bytes={len(b3)}"))
            m = re.search(r'player_aaaa\s*=\s*(\{.*?\})\s*</script>', t3, re.S)
            if m:
                try:
                    u = json.loads(m.group(1)).get("url")
                    if u:
                        return _finish(attempts, cat_url, detail_url,
                                       urllib.parse.urljoin(pl, u), referer=pl)
                except Exception:
                    pass
            plays = re.findall(r'https?://[^\s"\'<>\\]+?\.(?:m3u8|mp4)(?:\?[^\s"\'<>\\]*)?', t3)
            plays = [x for x in plays if "cover" not in x and ".jpg" not in x]
            if plays:
                return _finish(attempts, cat_url, detail_url, plays[0].rstrip(","), referer=pl)
            # iframe 播放器页再跟一层（E站等）
            iframes = re.findall(r'<iframe[^>]*src=["\']([^"\']+)["\']', t3)
            for fr in iframes[:2]:
                fr_url = urllib.parse.urljoin(pl, fr.replace(" ", "%20"))
                s4, _f4, b4, _e4 = fetch_page(fr_url, timeout=15)
                plays = re.findall(r'https?://[^\s"\'<>\\]+?\.(?:m3u8|mp4)(?:\?[^\s"\'<>\\]*)?',
                                   b4.decode("utf-8", "ignore").replace("\\/", "/"))
                attempts.append(_attempt(fr_url, "detail", s4 == 200, s4, None, f"bytes={len(b4)}"))
                if plays:
                    return _finish(attempts, cat_url, detail_url, plays[0].rstrip(","), referer=pl)
        return _finish(attempts, cat_url, detail_url, None, referer=detail_url,
                       play_detail="详情/播放页未提取到播放直链")
    return None

def _health_api_full(name, sources):
    attempts = []
    if name in ("51duanju", "huangguoai", "xigua"):
        return _health_hg(name, sources)
    if name == "huangguo-video":
        return _health_huangguo_video(name, sources)
    if name == "huangdou":
        return _health_huangdou(sources)
    if name == "hema":
        return _health_hema(sources)
    if name in MAC_HTML_PROFILES:
        return _health_mac_html(name, sources)
    if name == "cloudfront":
        return None  # 真无法模拟：health_checks 里只测目录标绿
    if name == "giri":
        doc = _json_get(CATALOG_PROBES[name], attempts, "catalog")
        rows = _rows(doc)
        vid = _find_first(rows, ["vod_id", "id"]) if rows else None
        if not vid:
            return None
        d = _json_get(f"https://m3u8.girigirilove.com/api.php/Vod/get_detail?vod_id={vid}", attempts, "detail")
        play = _find_first(d, ["vod_play_url", "play_url", "url"]) if d else None
        urls = re.findall(r"https?://[^\s$#]+", str(play or ""))
        return _finish(attempts, CATALOG_PROBES[name], vid, urls[0] if urls else None,
                       referer="https://m3u8.girigirilove.com/")
    if name == "sorani":
        headers = {"Referer": "https://www.sorani.net/", "Origin": "https://www.sorani.net"}
        doc = _json_get(CATALOG_PROBES[name], attempts, "catalog", headers=headers)
        rows = _rows(doc)
        if not rows:
            return None
        last_why = "detail has no play url"
        for row in rows[:3]:
            vid = row.get("id")
            d = _json_get(f"https://api.sorani.cc/sorani-cms/api/video/{vid}", attempts, "detail", headers=headers)
            eps = _find_first(d, ["episodes"]) if d else None
            if not isinstance(eps, list) or not eps:
                continue
            epid = eps[0].get("episodeId") or eps[0].get("id")
            pdoc = _json_get(f"https://api.sorani.cc/sorani-cms/api/video/episode/{epid}/play?lineCode=anime_jp_m3u8",
                             attempts, "play", headers=headers)
            data = (pdoc or {}).get("data") or {}
            play = data.get("playUrl") or data.get("hls")
            if play:
                return _finish(attempts, CATALOG_PROBES[name], vid, play, referer="https://www.sorani.net/")
            last_why = f"play canPlay={data.get('canPlay')} message={data.get('message') or 'no playUrl'}"
        return _finish(attempts, CATALOG_PROBES[name], rows[0].get("id"), None,
                       referer="https://www.sorani.net/", play_detail=last_why)
    if name == "2048ai":
        base = "https://mdaiapi.2346dv1m.work/api/v1"
        doc = _json_get(base + "/short-dramas?productId=1&sortBy=heat&page=1&size=1", attempts, "catalog")
        rows = _rows(_find_first(doc, ["data"]) if doc else None) or _rows(doc)
        vid = _find_first(rows, ["id"]) if rows else None
        if not vid:
            return None
        d = _json_get(f"{base}/short-dramas/{vid}?productId=1", attempts, "detail")
        play = _find_play(d) if d else None
        if play and isinstance(play, str) and play.startswith("/jpg"):
            play = "https://gwbe.jw5cqzrc.work/api/resource-pool/m3u8/decode/by/path?path=" + urllib.parse.quote(play, safe="")
        elif play and isinstance(play, str) and play.startswith("/api/"):
            play = "https://mdaiapi.2346dv1m.work" + play
        elif play and isinstance(play, str) and play.startswith("/"):
            play = base + "/m3u8/proxy?path=" + urllib.parse.quote(play, safe="")
        return _finish(attempts, base, vid, play, referer="https://2048ai.vip/")
    if name == "jinguo":
        base = "https://jinguoduanju.app"
        doc = _json_get(base + "/api/v1/dramas?displayArea=HOME_FEED", attempts, "catalog")
        rows = _rows(doc)
        vid = _find_first(rows, ["id"]) if rows else None
        if not vid:
            return None
        d = _json_get(f"{base}/api/v1/dramas/{vid}", attempts, "detail")
        eps = (d or {}).get("episodes") or []
        if not eps:
            return _finish(attempts, base, vid, None, play_detail="详情无分集")
        epid = eps[0].get("id")
        auth = _curl_json(base + "/api/v1/auth/device", attempts, "play", method="POST",
                          payload={"deviceId": "h5:" + str(uuid.uuid4()),
                                   "channelCode": None, "attributionToken": None},
                          headers={"Origin": base, "Referer": base + "/"})
        token = (auth or {}).get("token")
        if not token:
            return _finish(attempts, base, vid, None, play_detail="禁果设备注册未返回token")
        pdoc = _curl_json(f"{base}/api/v1/episodes/{epid}/play", attempts, "play",
                          headers={"Authorization": "Bearer " + token,
                                   "Origin": base, "Referer": base + "/"})
        play = (pdoc or {}).get("videoUrl")
        return _finish(attempts, base, vid, play, referer=base + "/",
                       play_detail="禁果play接口未返回videoUrl")
    if name == "huangju":
        auth = _curl_json("https://api.huangju.net/auth/guest", attempts, "catalog", method="POST",
                          payload={"deviceId": str(uuid.uuid4())},
                          headers={"Referer": "https://huangju.net/"})
        token = (auth or {}).get("token") or ((auth or {}).get("data") or {}).get("token")
        if not token:
            return None
        headers = {"Authorization": "Bearer " + token, "Referer": "https://huangju.net/"}
        doc = _json_get("https://api.huangju.net/dramas?page=1&sort=new", attempts, "catalog", headers=headers)
        rows = _rows(doc)
        if not rows:
            return None
        for row in rows[:3]:
            slug, vid = row.get("slug"), row.get("id")
            key = f"{slug}-{vid}" if slug and vid else str(vid)
            d = _json_get(f"https://api.huangju.net/dramas/{key}", attempts, "detail", headers=headers)
            if not d:
                continue
            eps = d.get("episodes") or []
            if not eps:
                continue
            epid = eps[0].get("id")
            # play 响应带 CloudFront 签名 Cookie，m3u8 必须带 cookie 经分发域拉
            play, cookie = None, ""
            try:
                cmd = ["curl", "-sS", "-i", "--max-time", "20", "-A", UA["User-Agent"],
                       "-H", "Authorization: Bearer " + token,
                       "-H", "Referer: https://huangju.net/",
                       f"https://api.huangju.net/play/{epid}"]
                r = subprocess.run(cmd, capture_output=True, timeout=30)
                # 代理 CONNECT 头块在前：按 JSON 起始切分，cookie 从全部头里抓
                idx = r.stdout.rfind(b"\r\n\r\n{")
                head, body = (r.stdout[:idx], r.stdout[idx + 4:]) if idx >= 0 else (r.stdout, b"")
                cookies = re.findall(rb"(?im)^set-cookie:\s*([^;\r\n]+)", head)
                cookie = "; ".join(c.decode("utf-8", "ignore") for c in cookies)
                pdoc = json.loads(body.decode("utf-8"))
                play = pdoc.get("url") or _find_play(pdoc)
                attempts.append(_attempt(f"https://api.huangju.net/play/{epid}", "play",
                                         bool(play), 200 if play else None,
                                         None if play else "no url",
                                         f"cookie={'yes' if cookie else 'no'}"))
            except Exception as e:
                attempts.append(_attempt(f"https://api.huangju.net/play/{epid}", "play",
                                         False, None, f"{type(e).__name__}: {e}"[:200]))
            if play and cookie:
                media = play
                try:
                    cmd = ["curl", "-sS", "--max-time", "15", "-A", UA["User-Agent"],
                           "-H", f"Cookie: {cookie}",
                           "-H", "Referer: https://huangju.net/",
                           "-w", "\n__HTTP__%{http_code}", media]
                    r = subprocess.run(cmd, capture_output=True, timeout=25)
                    m = re.search(rb"\n__HTTP__(\d{3})\s*$", r.stdout)
                    status = int(m.group(1)) if m else None
                    body = r.stdout[:m.start()] if m else r.stdout
                    ok = status == 200 and b"#EXTM3U" in body[:64]
                    attempts.append(_attempt(media, "play", ok, status,
                                             None if ok else f"http{status} signed-cookie m3u8",
                                             "cloudfront signed cookie"))
                    return _health_result({"catalog": _stage(True, "huangju"),
                                           "detail": _stage(True, key),
                                           "play": _stage(ok, host_of(play) if ok else f"http{status}")},
                                          attempts)
                except Exception as e:
                    attempts.append(_attempt(media, "play", False, None, f"{type(e).__name__}: {e}"[:200]))
            return _finish(attempts, "huangju", key, play, referer="https://huangju.net/",
                           play_detail="黄剧play接口未返回url")
        return _health_result({"catalog": _stage(True, "huangju"),
                               "detail": _stage(False, "详情接口异常: slug-id均失败"),
                               "play": _stage(False, "detail failed")}, attempts)
    return None

def _health_html_full(name, sources):
    return None


def health_checks(sources):
    names = sorted(KNOWN_SOURCES)  # 池内 sorani-api/huangju-api 等子组不是站源，不探

    def once(name):
        try:
            if name in MAC_CMS_SOURCES:
                result = _health_maccms(name, sources)
            elif name in PLAYLET_SOURCES:
                result = _health_playlet(name, sources)
            elif name == "hongguo":
                result = _health_hongguo(sources)
            else:
                result = _health_api_full(name, sources) or _health_catalog_only(name, sources)
                if name in NO_PLAY_TEST and result["stages"]["catalog"]["ok"]:
                    # 真无法模拟播放：去掉播放测试，目录通标绿不计异常
                    result["stages"]["detail"] = _stage(True, NO_PLAY_TEST[name])
                    result["stages"]["play"] = _stage(True, NO_PLAY_TEST[name])
        except Exception as e:  # noqa: BLE001
            stages = {"catalog": _stage(False, e), "detail": _stage(False, "error"),
                      "play": _stage(False, "error")}
            result = _health_result(stages, [_attempt("", "catalog", False, None, e)])
        stages = result["stages"]
        oks = [v["ok"] for v in stages.values() if v["ok"] is not None]
        status = "ok" if all(oks) else ("down" if not any(oks) else "degraded")
        return {"status": status, **result}

    def run(name):
        info = once(name)
        if info["status"] == "down":  # 整源全灭先重试一轮，防单轮网络瞬断误报（如黑桃）
            time.sleep(2)
            retry = once(name)
            # 两轮 attempts 都保留：down 时能看到每镜像两轮各自失败原因
            retry["attempts"] = info["attempts"] + retry["attempts"]
            retry["mirror_failures"] = [a for a in retry["attempts"] if a["ok"] is False]
            retry["retried"] = True
            return name, retry
        return name, info

    with concurrent.futures.ThreadPoolExecutor(max_workers=8) as ex:
        return dict(ex.map(run, names))



# ---------- 老地址探活：真实 API 路径 ----------
# 根路径 404 不代表死（API 型主机根常 404，如黄剧 api.huangju.net 根 404
# 但 /dramas 是真实目录接口）；dead_old 以真实 API 探活为准，根只作参考。
# 无已知 API 路径的源：连不上/410/5xx 才算死，根 404 单独不算死也不算活。
API_PROBE_PATHS = {
    **{n: "/api.php/provide/vod/?ac=list&pg=1" for n in MAC_CMS_SOURCES},
    "giri": "/api.php/Vod/get_list?page=1&limit=1",
    "sorani-api": "/sorani-cms/api/video?page=1&size=1",
    "huangju-api": "/dramas?page=1&sort=new",
    "jinguo": "/api/v1/dramas?page=1",
    "51duanju": "/ranks/hot/",
    "hema": "/browse",
}
IMAGE_HOST_HINTS = ("jpg", "img", "pic")  # 桃花 thjpg* 是图片域，不套目录 API


def _api_probe(name, url):
    """(path, status, ok, error)。ok=None 表示无 API 口径/跳过，不据此判死。"""
    host = host_of(url)
    if any(h in host for h in IMAGE_HOST_HINTS):
        return None, None, None, "image host skip"
    base = url.rstrip("/")
    if name in PLAYLET_SOURCES:
        try:
            status, _data = _playlet_post(base, "/api/theater/exploreList",
                                          {"page": "1", "limit": "1"})
            return "/api/theater/exploreList", status, True, None
        except Exception as e:  # noqa: BLE001
            return "/api/theater/exploreList", None, False, str(e)[:160]
    path = API_PROBE_PATHS.get(name)
    if not path:
        return None, None, None, None
    status, _final, body, err = fetch_page(base + path, timeout=15)
    if status is None or status >= 500:  # 瞬断重试一次
        time.sleep(1)
        status, _final, body, err = fetch_page(base + path, timeout=15)
    ok = status == 200 and len(body) > 20
    if ok and name in MAC_CMS_SOURCES:
        try:
            ok = bool(json.loads(body.decode("utf-8")).get("list"))
        except Exception:
            ok = False
    if ok and name == "huangju-api":
        try:
            doc = json.loads(body.decode("utf-8"))
            payload = doc.get("data") if isinstance(doc, dict) else None
            row = payload if isinstance(payload, dict) else doc
            ok = isinstance(row, dict) and isinstance(row.get("items"), list)
        except Exception:
            ok = False
    return path, status, ok, err or (None if ok else f"HTTP {status} bytes={len(body)}")


def compute_dead_old(results):
    """results=probe_pool 的根探活结果。逐条再用真实 API 复核后判死。"""
    jobs = [(name, r) for name, rows in sorted(results.items()) for r in rows]
    with concurrent.futures.ThreadPoolExecutor(max_workers=16) as ex:
        probes = list(ex.map(lambda j: _api_probe(j[0], j[1]["url"]), jobs))
    by_source = {}
    for (name, r), (path, api_status, api_ok, api_err) in zip(jobs, probes):
        root = r["status"]
        if api_ok is True:
            state = "alive"
        elif api_ok is False:
            state = "dead"
        elif root is None or root == 410 or root >= 500:
            state = "dead"
        elif root < 400:
            state = "alive"
        else:  # 根 404 等且无 API 口径：不判死，也不算可用线
            state = "unknown"
        by_source.setdefault(name, []).append(
            {**r, "api_path": path, "api_status": api_status,
             "api_ok": api_ok, "api_error": api_err, "state": state})
    dead_old = []
    for name, rows in sorted(by_source.items()):
        alive_n = sum(1 for r in rows if r["state"] == "alive")
        for r in rows:
            if r["state"] != "dead":
                continue
            reason = (f"api {r['api_path']} {r['api_error'] or 'HTTP ' + str(r['api_status'])}"
                      if r["api_ok"] is False else
                      r["error"] or f"HTTP {r['status']}")
            dead_old.append({"source": name, "url": r["url"], "status": r["status"],
                             "root_status": r["status"],
                             "api_path": r["api_path"], "api_status": r["api_status"],
                             "api_error": r["api_error"],
                             "location": r.get("location"), "error": r["error"],
                             "reason": reason, "is_last": len(rows) == 1,
                             "pool_total": len(rows), "alive_remaining": alive_n,
                             "last_alive_warning": alive_n == 0})
    return dead_old


# ---------- 候选接口验证 ----------
def validate_candidate(cand):
    source, url = cand["source"], cand["url"]
    base = url.rstrip("/")
    root_status, root_loc, _b, root_err = fetch(base + "/", timeout=10, limit=4096)
    api = {"path": None, "status": None, "ok": None}
    if source in PLAYLET_SOURCES:
        form = urllib.parse.urlencode(
            {"bundleId": "com.pwa.mater", "version": "1.3.2", "oauth_type": "web",
             "language": "zh", "via": "pwa", "page": "1", "limit": "1"}).encode()
        for path in ("/api/theater/exploreList", "/api.php/api/theater/exploreList"):
            # urllib POST 对这类站常被断，curl 可通（AI巡检同法）
            try:
                r = subprocess.run(
                    ["curl", "-s", "--max-time", "25", "-X", "POST", "-d", form.decode(),
                     "-H", "Content-Type: application/x-www-form-urlencoded",
                     "-H", f"Origin: {base}", "-H", f"Referer: {base}/",
                     "-w", "\n__HTTP__%{http_code}", base + path],
                    capture_output=True, timeout=35)
                m = re.search(rb"\n__HTTP__(\d{3})\s*$", r.stdout)
                s = int(m.group(1)) if m else None
                body = r.stdout[:m.start()] if m else r.stdout
            except Exception:
                s, body = None, b""
            api = {"path": path, "status": s, "ok": s == 200 and len(body) > 20}
            if api["ok"]:
                break
    elif source == "51duanju":
        s, _l, _b, _e = fetch(base + "/ranks/hot/", timeout=12, limit=4096)
        api = {"path": "/ranks/hot/", "status": s, "ok": s == 200}
    elif cand["kind"] in ("redirect_family", "publish_latest", "publish_backup") and source in MEDIA_BASES:
        s, _l, body, _e = fetch(base + "/api.php/provide/vod/?ac=list&pg=1", timeout=12)
        ok = False
        try:
            ok = s == 200 and bool(json.loads(body.decode("utf-8")).get("list"))
        except Exception:
            pass
        api = {"path": "/api.php/provide/vod/?ac=list&pg=1", "status": s, "ok": ok}
    return {**cand, "root_status": root_status, "root_location": root_loc,
            "root_error": root_err, "api": api}


def main():
    started = time.time()
    sources, revision = load_pool()
    pool_hosts = {host_of(u) for urls in sources.values() for u in urls if "{url}" not in u}
    rules = rewrite_rules()
    rewrite_hosts = {str(r.get(k, "")).lower() for r in rules for k in ("hostFrom", "hostTo")} - {""}
    publish_hosts = {host_of(u) for u in PUBLISH_PAGES.values()}
    # 地址发布页本身不是接口/真实站，用户确认后不再报候选
    suppressed_hosts = {"51djhub.com", "ygpdnfqn.cc"}
    known = pool_hosts | rewrite_hosts | publish_hosts | suppressed_hosts

    anomalies, partial, redirects, _results = probe_pool(sources)
    dead_old = compute_dead_old(_results)
    pages, structured, macrep, generic = publish_structured()
    media = media_hosts()
    health = health_checks(sources)

    # 当前全部信号（与 AI 报告对齐口径）
    signals = []
    for c in redirect_candidates(sources, redirects):
        signals.append({**c, "in_pool": False, "signal": True})
    for e in structured:
        if e["kind"] == "cover_blocked":
            continue
        in_pool = e["host"] in known
        # 替换类：新域名未被改写表覆盖才算信号；公布类：池外才算
        if e["kind"].endswith("_replace"):
            covered = any(r.get("source") == e["source"] and r.get("hostFrom") == e["from"]
                          and r.get("hostTo") == e["to"] for r in rules)
            in_effect = e["kind"] == "cover_replace" and e["to"] in media.get(e["source"], {}).get("cover_hosts", [])
            signals.append({**e, "in_pool": in_pool, "rewrite_covered": covered,
                            "in_effect": in_effect, "signal": not covered and not in_effect})
        else:
            signals.append({**e, "in_pool": in_pool, "signal": not in_pool and e["kind"] != "publish_image"})
    for name, info in macrep.items():
        signals.append({"source": name, "kind": "macrep", "label": "macrep最新公告",
                        "host": host_of(PUBLISH_PAGES[name]), "url": PUBLISH_PAGES[name],
                        "latest_date": info["latest_date"], "hosts": info["hosts"],
                        "in_pool": True, "signal": False})
        # macrep 迁移对里出现池/改写表/已知族外的新域名（鲨鱼/155 重点源）
        if name in DEEP_SOURCES:
            known_fams = {media_family(h) for h in known} | KNOWN_MEDIA_FAMILIES.get(name, set())
            for h in info.get("latest_hosts", []):
                if h not in known and media_family(h) not in known_fams:
                    signals.append({"source": name, "kind": "macrep_new_host",
                                    "label": "macrep新域名", "host": h,
                                    "url": f"https://{h}/", "in_pool": False, "signal": True})
    # 公告屏蔽名单含在用域名（池内或改写表 hostFrom）即信号
    for e in structured:
        if e["kind"] == "cover_blocked":
            in_use = sorted(set(e.get("hosts", [])) & known)
            signals.append({**e, "in_pool": bool(in_use), "in_use_blocked": in_use,
                            "signal": bool(in_use)})
    for name, info in media.items():
        known_fams = ({media_family(host_of(u)) for u in sources.get(name, []) if "{url}" not in u}
                      | {media_family(str(r.get(k, ""))) for r in rules
                         if r.get("source") == name for k in ("hostFrom", "hostTo")}
                      | KNOWN_MEDIA_FAMILIES.get(name, set()))
        for kind, hosts in (("cover", info["cover_hosts"]), ("play", info["play_hosts"])):
            for h in hosts:
                fam = media_family(h)
                is_new_fam = fam not in known_fams and h not in known
                signals.append({"source": name, "kind": f"media_{kind}",
                                "label": (f"新{'播放' if kind == 'play' else '封面'}域名族 {h}"
                                          if is_new_fam else f"{kind} host抽样"),
                                "host": h, "url": f"https://{h}/", "family": fam,
                                "in_pool": h in known, "signal": is_new_fam})

    prev = {}
    if STATE_PATH.exists():
        try:
            prev = json.loads(STATE_PATH.read_text(encoding="utf-8"))
        except Exception:
            prev = {}
    first_run = not prev

    # 发布页登记域名消失：仅当本轮发布页抓取成功且解析出条目才判定，
    # 403/抓取失败保留上轮清单、不误报消失。新增走 structured 信号候选机制。
    publish_hosts_cur = {}
    for e in structured:
        if e["kind"].startswith("publish_") and e["kind"] != "publish_image":
            publish_hosts_cur.setdefault(e["source"], set()).add(e["host"])
    prev_publish_hosts = {k: set(v) for k, v in (prev.get("publish_hosts") or {}).items()}
    publish_removed = {}
    publish_hosts_state = {k: sorted(v) for k, v in prev_publish_hosts.items()}
    for name, hosts in publish_hosts_cur.items():
        page = pages.get(name) or {}
        if page.get("status") == 200 and hosts:
            gone = sorted(prev_publish_hosts.get(name, set()) - hosts)
            if gone:
                publish_removed[name] = gone
            publish_hosts_state[name] = sorted(hosts)

    def sig_key(s):
        return f"{s['source']}|{s['kind']}|{s.get('from') or ''}->{s.get('host') or ''}|{s.get('latest_date') or ''}"

    prev_keys = set(prev.get("signal_keys", []))
    # 旧版状态无 signal_keys：结构化/媒体信号视为新（升级首轮对齐 AI 报告），
    # 跳转族按旧 redirects 的族去重，避免重复报已报过的换族。
    if prev and not prev_keys:
        for name, rows in prev.get("redirects", {}).items():
            for r in rows:
                prev_keys.add(f"{name}|redirect_family|->{r.get('host')}")
        # 族级：同族任一 host 已报过则整族不算新
        prev_fams = {(k.split("|")[0], family(k.split("->")[-1])) for k in prev_keys}
    else:
        # 跳转族按族diff：热浪子域名每次轮换，同族已报过不算新
        prev_fams = {(k.split("|")[0], family(k.split("->")[-1].split("|")[0]))
                     for k in prev_keys if "|redirect_family|" in k}
    new_signals = []
    for s in signals:
        if not s.get("signal"):
            continue
        if sig_key(s) in prev_keys:
            continue
        if s["kind"] == "redirect_family" and (s["source"], s.get("family")) in prev_fams:
            continue
        new_signals.append(s)
    # macrep 日期变新也算新信号
    for s in signals:
        if s["kind"] == "macrep" and s.get("latest_date"):
            old = (prev.get("macrep") or {}).get(s["source"], {}).get("latest_date")
            if old and s["latest_date"] > old:
                new_signals.append({**s, "signal": True, "label": f"macrep新公告{s['latest_date']}"})
    # 媒体 host 新出现（上次抽样没有且不在改写表）
    prev_media = prev.get("media_hosts", {})
    new_media = {}
    for name, info in media.items():
        old_hosts = set((prev_media.get(name) or {}).get("cover_hosts", [])) | \
            set((prev_media.get(name) or {}).get("play_hosts", []))
        cur = set(info["cover_hosts"]) | set(info["play_hosts"])
        fresh = sorted(h for h in cur - old_hosts if h not in rewrite_hosts) if old_hosts else []
        if fresh:
            new_media[name] = fresh

    # 通用发布页新域名：连续两轮才报（滤广告轮换）
    generic_extra = {n: [h for h in hosts if h not in known] for n, hosts in generic.items()}
    generic_extra = {n: v for n, v in generic_extra.items() if v}
    prev_pending = prev.get("publish_pending", {})
    prev_generic = prev.get("generic_extra", {})
    new_generic, publish_pending = {}, {}
    for name, hosts in generic_extra.items():
        fresh = [h for h in hosts if h not in prev_generic.get(name, [])]
        confirmed = [h for h in fresh if h in prev_pending.get(name, [])]
        pending = [h for h in fresh if h not in confirmed]
        if confirmed:
            new_generic[name] = confirmed
        if pending:
            publish_pending[name] = pending

    new_anomalies = {k: v for k, v in anomalies.items() if k not in prev.get("anomalies", {})}
    recovered = sorted(set(prev.get("anomalies", {})) - set(anomalies))
    revision_changed = bool(prev) and prev.get("revision") != revision
    prev_health = prev.get("health", {})
    health_changes = []
    for name, info in sorted(health.items()):
        old = (prev_health.get(name) or {}).get("status")
        if prev_health and old != info["status"]:
            health_changes.append({"source": name, "from": old, "to": info["status"],
                                   "stages": info["stages"],
                                   "mirror_failures": info.get("mirror_failures", [])})

    # 候选 = 新信号 + 当前信号中的换址/公布类（去重），逐个接口验证
    cand_map = {}
    for s in signals:
        if s.get("signal") and s["kind"] not in ("macrep", "cover_blocked"):
            cand_map[(s["source"], s["host"])] = {
                "source": s["source"], "kind": s["kind"], "url": s["url"], "host": s["host"],
                "label": s.get("label"), "from": s.get("from"), "to": s.get("to"),
                "is_new": s in new_signals}
    for name, hosts in new_generic.items():
        for h in hosts:
            cand_map[(name, h)] = {"source": name, "kind": "publish_generic",
                                   "url": f"https://{h}/", "host": h, "is_new": True}
    # 重点源与媒体新族优先，防候选上限把桃花新族截掉（2027-01-02 tjm3u8 被 40 上限吞）
    cand_list = sorted(cand_map.values(),
                       key=lambda c: (c["source"] not in DEEP_SOURCES,
                                      not c["kind"].startswith("media_"),
                                      c["source"], c["host"]))[:60]
    with concurrent.futures.ThreadPoolExecutor(max_workers=4) as ex:
        candidates = list(ex.map(validate_candidate, cand_list)) if cand_list else []

    changed = bool(not first_run and (new_anomalies or recovered or new_signals
                                       or new_generic or new_media or revision_changed or health_changes
                                       or publish_removed))

    # 每日地址列表：每源当前池首 + 候选新地址（全局编号、可点击）。
    # 池首若是反代模板（{url}）不可点击，另给 head_direct 首条直连。
    cand_by_source = {}
    for c in candidates:
        cand_by_source.setdefault(c["source"], []).append(c)
    pool, address_lines, cand_no = [], [], 0
    pool_names = [n for n in sources if not n.startswith("_")] + [n for n in cand_by_source if n not in sources]
    for name in pool_names:
        urls = sources.get(name, [])
        direct = [u for u in urls if "{url}" not in u]
        entry_cands = []
        for c in cand_by_source.get(name, []):
            cand_no += 1
            entry_cands.append({
                "no": cand_no, "url": c["url"], "host": c["host"],
                "kind": c["kind"], "label": c.get("label"),
                "from": c.get("from"), "to": c.get("to"),
                "is_new": bool(c.get("is_new")),
                "root_status": c.get("root_status"),
                "api_status": (c.get("api") or {}).get("status"),
                "api_ok": (c.get("api") or {}).get("ok"),
            })
        head_direct = direct[0] if direct else None
        pool.append({
            "source": name,
            "head": urls[0] if urls else None,
            "head_is_proxy": bool(urls and "{url}" in urls[0]),
            "head_direct": head_direct,
            "count": len(urls),
            "anomaly": name in anomalies,
            "partial_failure": partial.get(name),
            "candidates": entry_cands,
        })
        line = f"{name} 池首 {head_direct or '（无直连）'}（共{len(urls)}条）"
        if pool[-1]["head_is_proxy"]:
            line += "［池首为反代模板］"
        if pool[-1]["anomaly"]:
            line += "［异常］"
        address_lines.append(line)
        for c in entry_cands:
            tag = "新" if c["is_new"] else "候选"
            api = f" 接口{c['api_status']}" if c["api_status"] is not None else ""
            address_lines.append(f"  {c['no']}. [{tag}] {c['url']}（根{c['root_status']}{api}）")

    # 逐源明细文本：workflow 日志只有 stdout，报告文件留在 runner 取不回，
    # 故 health_all stages / dead_old 全URL / down每镜像原因必须进 stdout。
    dead_by_source = {}
    for d in dead_old:
        dead_by_source.setdefault(d["source"], []).append(d)
    cand_new_by_source = {}
    for c in candidates:
        cand_new_by_source.setdefault(c["source"], []).append(c)
    health_change_by_source = {c["source"]: c for c in health_changes}
    detail_lines = [f"站源巡检 {time.strftime('%Y-%m-%dT%H:%M:%S%z')} 池revision={revision}"]
    ordered = [n for n in DEEP_SOURCES if n in health] + [n for n in sorted(health) if n not in DEEP_SOURCES]
    for name in ordered:
        info = health.get(name)
        changes = []
        # 当前全部候选都进变更行（不只本轮新）：未处理信号不能因状态 diff 消失，
        # 2027-01-02 thjpg27 即因此漏报。标注记忆过滤在表单生成侧。
        for c in cand_new_by_source.get(name, []):
            tag = "新候选" if c.get("is_new") else "候选(持续)"
            label = f"[{c['label']}] " if c.get("label") else ""
            changes.append(f"{tag} {label}{c['url']} 根{c.get('root_status')} 接口{(c.get('api') or {}).get('status')}")
        for sig in signals:
            if sig["source"] != name or not sig.get("signal"):
                continue
            if sig["kind"] == "cover_blocked":
                changes.append(f"公告移动屏蔽名单含在用域名 {','.join(sig.get('in_use_blocked', []))}")
        minfo = media.get(name) or {}
        if name in DEEP_SOURCES and minfo.get("cover_url") and minfo.get("cover_status") != 200:
            changes.append(f"封面采样验活失败 {minfo['cover_url']} status={minfo.get('cover_status')} error={minfo.get('cover_error')}")
        for h in publish_removed.get(name, []):
            changes.append(f"发布页登记消失 https://{h}/")
        pp = (pages.get(name) or {}).get("publish_parse") or {}
        if pp.get("degraded"):
            changes.append(pp.get("note") or "发布页抓取失败")
        hc = health_change_by_source.get(name)
        if hc:
            changes.append(f"健康 {hc['from']}->{hc['to']}")
        detail_lines.append(f"站源名：{name}{'【重点】' if name in DEEP_SOURCES else ''}")
        detail_lines.append(f"变更：{'；'.join(changes) if changes else '无'}")
        if info:
            st = info["stages"]
            def _fmt(stage):
                v = st.get(stage) or {}
                mark = "skip" if v.get("ok") is None else ("ok" if v.get("ok") else "FAIL")
                return f"{stage}={mark}({v.get('detail') or ''})"
            play_ok = (st.get("play") or {}).get("ok")
            play_word = ("异常" if info["status"] in ("down", "degraded")
                         else ("异常" if play_ok is not True else "正常"))
            detail_lines.append(
                f"播放：{play_word} status={info['status']} "
                f"{_fmt('catalog')} {_fmt('detail')} {_fmt('play')}")
            if info["status"] in ("down", "degraded"):
                for a in info.get("mirror_failures", []):
                    detail_lines.append(
                        f"镜像失败：{a['mirror']} stage={a['stage']} status={a['status']} "
                        f"error={a['error']} detail={a['detail']}")
        else:
            detail_lines.append("播放：未测（池子组，无独立健康探针）")
        for d in dead_by_source.get(name, []):
            warn = "［无可用线警告］" if d["last_alive_warning"] else ""
            last = "［最后一条］" if d["is_last"] else ""
            detail_lines.append(
                f"老地址不可用：{d['url']} status={d['status']} reason={d['reason']} "
                f"location={d['location']} alive_remaining={d['alive_remaining']}/{d['pool_total']}{warn}{last}")
        detail_lines.append("")


    report = {
        "checked_at": time.strftime("%Y-%m-%dT%H:%M:%S%z"),
        "elapsed_secs": round(time.time() - started, 1),
        "pool_revision": revision, "pool_groups": len(sources),
        "first_run_baseline": first_run, "changed": changed,
        "revision_changed": revision_changed,
        "new_anomalies": new_anomalies, "recovered": recovered,
        "anomalies_all": sorted(anomalies), "anomalies_detail": anomalies,
        "partial_failures": partial,
        "redirects": redirects,
        "signals_all": signals, "new_signals": new_signals,
        "new_media_hosts": new_media, "media_hosts": media,
        "health_all": health, "health_changes": health_changes,
        "dead_old": dead_old,
        "health_down": sorted(n for n, v in health.items() if v["status"] == "down"),
        "health_degraded": sorted(n for n, v in health.items() if v["status"] == "degraded"),
        "macrep": macrep, "publish_pages": pages,
        "publish_removed": publish_removed,
        "new_publish_domains": new_generic,
        "candidates": candidates,
        "pool": pool,
        "address_list": address_lines,
        "detail_lines": detail_lines,
        "note": "只报告不改池；候选等用户大陆实测批准。服务器网络不代表大陆可用。pool为每源池首+候选新地址（编号可点击），address_list为其文本版，每日照贴；signals_all为当前全部信号，new_signals为本轮新出现。",
    }
    if not DRY:
        STATE_PATH.write_text(json.dumps({
            "revision": revision, "anomalies": anomalies, "partial": partial,
            "redirects": redirects, "signal_keys": sorted({sig_key(s) for s in signals}),
            "macrep": macrep, "media_hosts": media,
            "generic_extra": generic_extra, "publish_pending": publish_pending,
            "publish_hosts": publish_hosts_state,
            "health": health, "dead_old": dead_old,
            "checked_at": report["checked_at"],
        }, ensure_ascii=False, indent=1), encoding="utf-8")
    REPORT_PATH.write_text(json.dumps(report, ensure_ascii=False, indent=1), encoding="utf-8")
    # stdout 即 workflow 日志：先逐源明细文本，再完整 JSON 摘要（多行，日志可检索取回）。
    # health_all 含每源 stages+attempts+mirror_failures，dead_old 含全URL/status/reason。
    print("\n".join(detail_lines))
    print("===SOURCE_CHECK_JSON===")
    print(json.dumps({k: report[k] for k in
                      ("checked_at", "elapsed_secs", "pool_revision", "changed",
                       "anomalies_all", "anomalies_detail", "partial_failures",
                       "new_signals", "candidates", "pool", "address_list",
                       "publish_removed", "publish_pages",
                       "health_all", "health_changes", "health_down",
                       "health_degraded", "dead_old", "detail_lines")},
                     ensure_ascii=False, indent=1))
    return 0


if __name__ == "__main__":
    sys.exit(main())
