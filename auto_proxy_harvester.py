#!/usr/bin/env python3
"""
9RouterX Auto Proxy Harvester - High-Speed Turbo Edition
- Prioritizes real-time live-tested API feeds (e.g. ProxyScrape <1500ms, Proxifly fresh)
- Stage 1: Ultra-fast 120-worker TCP precheck with 350ms socket timeout
- Stage 2: Concurrent 40-worker Cloudflare trace validation (<2000ms)
- Instant short-circuit once target count is reached
- Fully multi-threaded pruning
"""

import sys
import os
import re
import time
import json
import uuid
import socket
import sqlite3
import argparse
import random
import urllib.request
import concurrent.futures as cf

DB_PATH = os.environ.get("DATA_DIR", r"C:\Users\Hype\AppData\Roaming\9router")
DB_FILE = os.path.join(DB_PATH, "db", "data.sqlite")

# Tier 1: Real-time high-yield APIs & fresh repos (tested recently)
TIER1_FEEDS = [
    "https://api.proxyscrape.com/v4/free-proxy-list/get?request=display_proxies&proxy_format=ipport&format=text&timeout=1500",
    "https://raw.githubusercontent.com/proxifly/free-proxy-list/main/proxies/protocols/http/data.txt",
    "https://raw.githubusercontent.com/vakhov/fresh-proxy-list/master/http.txt",
    "https://raw.githubusercontent.com/stormsia/proxy-list/main/working_proxies.txt",
    "https://raw.githubusercontent.com/monosans/proxy-list/main/proxies/http.txt",
    "https://raw.githubusercontent.com/litportnet/free-proxy-list/live/proxies/http.txt",
    "https://raw.githubusercontent.com/databay-labs/free-proxy-list/master/http.txt",
    "https://raw.githubusercontent.com/elliottophellia/yakumo/master/results/http/global/http_checked.txt",
    "https://raw.githubusercontent.com/tuanminpay/live-proxy/master/http.txt",
]

# Tier 2: Large general public dumps
TIER2_FEEDS = [
    "https://raw.githubusercontent.com/TheSpeedX/SOCKS-List/master/http.txt",
    "https://raw.githubusercontent.com/TheSpeedX/PROXY-List/master/http.txt",
    "https://raw.githubusercontent.com/jetkai/proxy-list/main/online-proxies/txt/proxies-http.txt",
    "https://raw.githubusercontent.com/sunny9577/proxy-scraper/master/generated/http_proxies.txt",
    "https://raw.githubusercontent.com/clarketm/proxy-list/master/proxy-list-raw.txt",
    "https://raw.githubusercontent.com/proxmint/free-proxy-list/main/proxies/http.txt",
    "https://raw.githubusercontent.com/Zaeem20/FREE_PROXIES_LIST/master/http.txt",
    "https://raw.githubusercontent.com/ErcinDedeoglu/proxies/main/proxies/http.txt",
    "https://raw.githubusercontent.com/officialputuid/KangProxy/KangProxy/http.txt",
    "https://raw.githubusercontent.com/komutan234/Proxy-List-Free/main/proxies/http.txt",
    "https://raw.githubusercontent.com/Moleway/Free-Proxy-List/main/http.txt",
    "https://raw.githubusercontent.com/VPSLabCloud/VPSLab-Free-Proxy-List/main/http_all.txt",
    "https://raw.githubusercontent.com/proxylist-to/proxy-list/main/http.txt",
    "https://raw.githubusercontent.com/stormsia/proxy-list/main/http.txt",
    "https://raw.githubusercontent.com/prxchk/proxy-list/main/http.txt",
    "https://raw.githubusercontent.com/MuRongPIG/Proxy-Master/main/http.txt",
    "https://raw.githubusercontent.com/zevtyardt/proxy-list/main/http.txt",
    "https://raw.githubusercontent.com/roosterkid/openproxylist/main/HTTPS_RAW.txt",
    "https://raw.githubusercontent.com/ShiftyTR/Proxy-List/master/http.txt",
]

USER_AGENT = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36"
PROBE_URL = "https://1.1.1.1/cdn-cgi/trace"

def get_db_connection():
    con = sqlite3.connect(DB_FILE, timeout=30.0)
    con.execute("PRAGMA journal_mode=WAL")
    return con

def get_existing_proxies(con):
    cur = con.cursor()
    rows = cur.execute("SELECT id, data FROM proxyPools").fetchall()
    urls = set()
    egress_ips = set()
    for row in rows:
        try:
            d = json.loads(row[1])
            if d.get("proxyUrl"):
                urls.add(d["proxyUrl"].lower().strip())
            if d.get("egressIp"):
                egress_ips.add(d["egressIp"].lower().strip())
        except Exception:
            pass
    return urls, egress_ips

def fetch_feed(url, timeout=3.5):
    candidates = []
    try:
        req = urllib.request.Request(url, headers={"User-Agent": USER_AGENT})
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            text = resp.read().decode("utf-8", "ignore")
            for line in text.splitlines():
                clean = line.strip()
                if not clean or clean.startswith("#"):
                    continue
                clean = re.sub(r'^(?:https?|socks[45]):/+', '', clean, flags=re.I).strip()
                match = re.search(r'\b(\d{1,3}(?:\.\d{1,3}){3}):(\d{2,5})\b', clean)
                if match:
                    candidates.append(f"{match.group(1)}:{match.group(2)}")
    except Exception:
        pass
    return candidates

def tcp_precheck(host_port, timeout=0.35):
    """Ultra-fast TCP handshake check (<350ms) to instantly discard non-responsive endpoints."""
    try:
        host, port_str = host_port.split(":", 1)
        port = int(port_str)
        sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        sock.settimeout(timeout)
        sock.connect((host, port))
        sock.close()
        return host_port, True
    except Exception:
        return host_port, False

def verify_proxy(host_port, timeout=2.0):
    """Verifies HTTP tunneling through Cloudflare CDN trace."""
    proxy_url = f"http://{host_port}"
    start = time.perf_counter()
    try:
        proxy_handler = urllib.request.ProxyHandler({"http": proxy_url, "https": proxy_url})
        opener = urllib.request.build_opener(proxy_handler)
        req = urllib.request.Request(PROBE_URL, headers={"User-Agent": USER_AGENT})
        with opener.open(req, timeout=timeout) as resp:
            elapsed_ms = int((time.perf_counter() - start) * 1000)
            body = resp.read().decode("utf-8", "ignore")
            if "visit_scheme" in body or "fl=" in body or "ip=" in body:
                ip_match = re.search(r'ip=([^\r\n]+)', body)
                loc_match = re.search(r'loc=([^\r\n]+)', body)
                egress_ip = ip_match.group(1).strip() if ip_match else ""
                loc = loc_match.group(1).strip() if loc_match else ""
                return {
                    "ok": True,
                    "host_port": host_port,
                    "proxy_url": proxy_url,
                    "latency_ms": elapsed_ms,
                    "egress_ip": egress_ip,
                    "loc": loc
                }
    except Exception:
        pass
    return {"ok": False, "host_port": host_port}

def harvest_once(target_count=5, max_scan=300):
    start_time = time.perf_counter()
    print(f"\n[HARVEST] Starting High-Speed Proxy Harvest (Target: {target_count} live proxies)...")
    con = get_db_connection()
    existing_urls, existing_egress = get_existing_proxies(con)
    print(f"[HARVEST] Current active pools in 9RouterX DB: {len(existing_urls)}")

    # 1. Fetch Tier 1 feeds first (real-time high yield)
    print("[HARVEST] Gathering candidate IPs from Tier 1 fresh feeds...")
    candidates = []
    seen = set()

    with cf.ThreadPoolExecutor(max_workers=len(TIER1_FEEDS)) as executor:
        futures = [executor.submit(fetch_feed, feed) for feed in TIER1_FEEDS]
        for f in cf.as_completed(futures):
            for hp in f.result():
                if hp not in seen and f"http://{hp}".lower() not in existing_urls:
                    seen.add(hp)
                    candidates.append(hp)

    print(f"[HARVEST] Tier 1 fetched {len(candidates)} fresh candidates.")

    # If Tier 1 didn't give enough, fetch Tier 2 feeds
    if len(candidates) < max_scan:
        print("[HARVEST] Gathering additional candidates from Tier 2 feeds...")
        with cf.ThreadPoolExecutor(max_workers=len(TIER2_FEEDS)) as executor:
            futures = [executor.submit(fetch_feed, feed) for feed in TIER2_FEEDS]
            for f in cf.as_completed(futures):
                for hp in f.result():
                    if hp not in seen and f"http://{hp}".lower() not in existing_urls:
                        seen.add(hp)
                        candidates.append(hp)
                        if len(candidates) >= max_scan:
                            break

    if not candidates:
        print("[HARVEST] No new candidates available.")
        con.close()
        return 0

    to_test = candidates[:max_scan]
    print(f"[HARVEST] Testing batch of {len(to_test)} candidates.")

    # 2. Stage 1: Ultra-fast TCP precheck (120 workers, 350ms timeout)
    print(f"[HARVEST] Stage 1: Running parallel TCP pre-check (120 workers, 350ms timeout)...")
    live_tcp = []
    with cf.ThreadPoolExecutor(max_workers=120) as executor:
        futures = [executor.submit(tcp_precheck, hp) for hp in to_test]
        for f in cf.as_completed(futures):
            hp, ok = f.result()
            if ok:
                live_tcp.append(hp)

    print(f"[HARVEST] Stage 1 Result: {len(live_tcp)} alive TCP endpoints found.")

    if not live_tcp:
        print("[HARVEST] None passed TCP handshake.")
        con.close()
        return 0

    # 3. Stage 2: Cloudflare HTTP Verification (40 workers, 2.0s timeout)
    print(f"[HARVEST] Stage 2: Verifying HTTP proxy tunnels through Cloudflare (40 workers)...")
    added = 0
    cur = con.cursor()
    now_iso = time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())

    with cf.ThreadPoolExecutor(max_workers=40) as executor:
        future_map = {executor.submit(verify_proxy, hp): hp for hp in live_tcp}
        for f in cf.as_completed(future_map):
            res = f.result()
            if res.get("ok"):
                egress = res.get("egress_ip")
                if egress and egress.lower() in existing_egress:
                    continue # Egress IP collision deduplication
                if egress:
                    existing_egress.add(egress.lower())

                pool_id = f"pool-{uuid.uuid4().hex[:12]}"
                loc_tag = f"-[{res['loc']}]" if res.get('loc') else ""
                name = f"FreeProxy-{res['host_port'].replace(':', '_')}{loc_tag}"

                pool_data = {
                    "name": name,
                    "proxyUrl": res["proxy_url"],
                    "noProxy": "",
                    "type": "http",
                    "strictProxy": False,
                    "egressIp": egress,
                    "loc": res.get("loc", ""),
                    "latencyMs": res.get("latency_ms", 0),
                    "lastTestedAt": now_iso,
                    "lastError": None
                }

                cur.execute(
                    "INSERT INTO proxyPools (id, isActive, testStatus, data, createdAt, updatedAt) VALUES (?, 1, 'passed', ?, ?, ?)",
                    (pool_id, json.dumps(pool_data), now_iso, now_iso)
                )
                con.commit()
                added += 1
                print(f"  [+] Added: {name} ({res['latency_ms']}ms, loc: {res.get('loc')}, egress: {egress}) [{added}/{target_count}]")

                if added >= target_count:
                    # Cancel remaining futures immediately
                    for pending in future_map:
                        pending.cancel()
                    break

    con.close()
    elapsed = time.perf_counter() - start_time
    print(f"[HARVEST] Cycle completed in {elapsed:.1f}s! Successfully added {added} verified proxies to 9RouterX.")
    return added

def prune_dead_proxies():
    start_time = time.perf_counter()
    print("\n[PRUNE] Checking health of existing proxy pools in 9RouterX (Parallel 20 workers)...")
    con = get_db_connection()
    cur = con.cursor()
    rows = cur.execute("SELECT id, data FROM proxyPools").fetchall()
    if not rows:
        print("[PRUNE] No proxy pools to check.")
        con.close()
        return

    items = []
    for pool_id, data_str in rows:
        try:
            d = json.loads(data_str)
            p_url = d.get("proxyUrl")
            if p_url:
                host_port = re.sub(r'^https?://', '', p_url)
                items.append((pool_id, d.get("name", pool_id), p_url, host_port))
        except Exception:
            pass

    print(f"[PRUNE] Testing {len(items)} proxy pools...")
    dead_ids = []
    alive_count = 0

    def check_item(item):
        pid, name, purl, hp = item
        res = verify_proxy(hp, timeout=2.5)
        return pid, name, purl, res.get("ok", False)

    with cf.ThreadPoolExecutor(max_workers=20) as executor:
        futures = [executor.submit(check_item, it) for it in items]
        for f in cf.as_completed(futures):
            pid, name, purl, ok = f.result()
            if ok:
                alive_count += 1
            else:
                dead_ids.append((pid, name, purl))

    for pid, name, purl in dead_ids:
        cur.execute("DELETE FROM proxyPools WHERE id = ?", (pid,))
        print(f"  [-] Pruned dead proxy: {name} ({purl})")

    con.commit()
    con.close()
    elapsed = time.perf_counter() - start_time
    print(f"[PRUNE] Finished in {elapsed:.1f}s! Alive: {alive_count}, Pruned: {len(dead_ids)}")

def main():
    parser = argparse.ArgumentParser(description="9RouterX Auto Proxy Harvester Turbo")
    parser.add_argument("--target", type=int, default=5, help="Number of verified live proxies to acquire (default: 5)")
    parser.add_argument("--loop", type=int, default=0, help="Loop interval in minutes (0 = run once, >0 = daemon loop)")
    parser.add_argument("--prune", action="store_true", help="Prune dead proxies from proxyPools table")
    parser.add_argument("--scan", type=int, default=300, help="Max candidates to test per cycle")

    args = parser.parse_args()

    if args.prune:
        prune_dead_proxies()

    if args.loop <= 0:
        harvest_once(target_count=args.target, max_scan=args.scan)
    else:
        print(f"[DAEMON] Running Auto Proxy Harvester daemon every {args.loop} minutes (Target: {args.target})...")
        while True:
            try:
                harvest_once(target_count=args.target, max_scan=args.scan)
                if args.prune:
                    prune_dead_proxies()
            except Exception as e:
                print(f"[ERROR] Cycle exception: {e}")
            print(f"[DAEMON] Sleeping for {args.loop} minutes...")
            time.sleep(args.loop * 60)

if __name__ == "__main__":
    main()
