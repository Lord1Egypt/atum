"""Headless browser check of the ATUM dashboard.

Loads the dashboard with the API token, asserts that no fabricated sample
figures are shown, creates and starts an autonomous experiment from the Runs
tab, waits for a cycle with a filled fictional order, stops it, and checks
that the Trades tab shows the resulting long position. Screenshots are saved.

Run against a running stack, for example:
  docker compose exec -T atum atum auth-token > /tmp/atum_token
  docker run --rm --network host -v "$PWD/scripts:/s" -v /tmp:/work \
    mcr.microsoft.com/playwright/python:v1.48.0-jammy \
    sh -c "pip install -q playwright==1.48.0 && mkdir -p /work/out && \
           ATUM_URL=http://127.0.0.1:9090 ATUM_TOKEN_FILE=/work/atum_token python /s/ui_check.py"
"""
import os
from playwright.sync_api import sync_playwright
token = open(os.environ.get('ATUM_TOKEN_FILE', '/work/token')).read().strip()
base = os.environ.get('ATUM_URL', 'http://127.0.0.1:9090')
errors = []
with sync_playwright() as p:
    b = p.chromium.launch()
    pg = b.new_page(viewport={'width': 1440, 'height': 900})
    pg.on('pageerror', lambda e: errors.append(str(e)))
    foreign = []
    pg.on('request', lambda r: foreign.append(r.url) if not r.url.startswith((base, 'data:', 'ws://127.0.0.1', 'ws://localhost')) else None)
    resp = pg.goto(f'{base}/#token={token}')
    pg.wait_for_timeout(2500)
    assert '#token' not in pg.url, 'token fragment not removed: ' + pg.url
    csp = resp.headers.get('content-security-policy', '')
    assert "script-src 'self'" in csp and "frame-ancestors 'none'" in csp, 'weak CSP: ' + csp
    assert pg.evaluate("localStorage.getItem('atum_token')") is None, 'token persisted in localStorage'
    assert pg.evaluate("sessionStorage.getItem('atum_token')"), 'token not kept for the session'
    assert not pg.query_selector('script[src*="tradingview"], iframe'), 'third-party widget present'
    assert not foreign, 'requests to third-party hosts: ' + ', '.join(foreign[:5])
    pg.screenshot(path=os.environ.get('ATUM_SHOTS', '/work/out') + '/overview.png')
    body = pg.inner_text('body')
    for fake in ['10,245.80', '68.5%', '$70.2k', '94W', '+$747.00', '0.05 @', 'Hyperliquid', 'DEMO']:
        assert fake not in body, 'fabricated value visible: ' + fake
    assert 'SYNTHETIC' in body, 'synthetic quotes must be labeled SYNTHETIC'
    pg.get_by_title('Runs').click()
    pg.wait_for_timeout(800)
    pg.fill('input[placeholder="Name"]', 'ui-check')
    pg.fill('textarea[placeholder="Objective"]', 'Observe BTC; abstain unless evidence supports a fictional order')
    pg.fill('input[placeholder="Symbols (comma-separated)"]', 'BTC/USDT')
    pg.get_by_role('button', name='Create').click()
    pg.wait_for_timeout(1500)
    pg.get_by_role('button', name='Start').click()
    for _ in range(20):
        pg.wait_for_timeout(1000)
        if 'get_price' in pg.inner_text('body') and 'cycle' in pg.inner_text('body'):
            break
    txt = pg.inner_text('body')
    assert 'running' in txt.lower(), 'experiment not running'
    assert 'get_price' in txt, 'no cycle with tools shown'
    pg.screenshot(path=os.environ.get('ATUM_SHOTS', '/work/out') + '/runs.png')
    pg.get_by_role('button', name='Stop').click()
    pg.wait_for_timeout(1500)
    assert 'stopped' in pg.inner_text('body').lower()
    pg.get_by_title('Analytics').click(); pg.wait_for_timeout(500)
    assert 'Analytics not connected yet' in pg.inner_text('body')
    pg.get_by_title('Trades').click(); pg.wait_for_timeout(1500)
    pg.screenshot(path=os.environ.get('ATUM_SHOTS', '/work/out') + '/trades.png')
    trades = pg.inner_text('body')
    b.close()
print('page errors:', errors)
assert 'place_order (ok)' in txt, 'order not filled in cycle'
assert 'Long' in trades and 'Short' not in trades, 'position side wrong or missing'
print('trades shows the fictional long position')
print('UI CHECK PASS')
