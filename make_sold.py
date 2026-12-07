#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
Hermes 工程5: seed で「sold 設計」だったのに実際は販売中のまま残っている
商品を、設計どおり購入して sold にする後追いスクリプト

背景 (2026-12-08未明に判明):
  seed スクリプト群の注文 POST は全件失敗していた。原因はペイロードの
  フィールド名で、スクリプトは shippingAddressSnapshot を送っていたが
  バックエンドの CreateOrderRequest が読むのは shippingAddress。
  住所が無い注文は 400 (配送先住所が設定されていません) になり、
  商品だけ作成されて sold にならなかった。
  本スクリプトは正しい shippingAddress で注文し直す。

使い方 (seed_accounts.json があるディレクトリで実行):
  python3 make_sold.py           # ドライラン (対象と合計金額を表示)
  python3 make_sold.py --apply   # 実際に注文する

注意:
  - 対象は各 seed スクリプトで sold 設計だった商品 (タイトル完全一致で特定)
  - 既に sold の商品・見つからない商品はスキップして報告する
  - 開催中のイベント (10%OFF等) が自動適用される場合があり、その分は
    表示価格より安くなることがある (残高は全員分足りる設計)
  - このスクリプトは Hermes のリポジトリには何も書きません
"""
import json
import sys
import time
import urllib.parse
import urllib.request
import urllib.error
from http.cookiejar import CookieJar
from pathlib import Path

API_BASE = "https://hermes-henna-rho.vercel.app/api"
UA = {"User-Agent": "HermesMakeSold/1.0"}
ACCOUNTS_FILE = Path("seed_accounts.json")

ADDRESS = {"postalCode": "150-0001", "address": "東京都渋谷区神宮前1-1-1"}

# 購入者キー -> sold 設計だった商品タイトル
PLAN = {
    "buyer": [
        "チャート式 数学I+A 青チャート 新課程対応",
        "メカニカルキーボード 茶軸 テンキーレス 日本語配列",
        "本革トートバッグ A4対応 ブラウン 通勤用",
        "マグカップ ペアセット 北欧デザイン 350ml",
        "ヨガマット 6mm グリーン 収納ストラップ付き",
        "TOEIC L&R TEST 公式問題集 10",
        "ポータブルCDプレーヤー 音飛び防止 リモコン付き",
        "ミニショルダーバッグ レディース 合皮 ベージュ",
        "ビールグラス 6個セット 薄口グラス",
    ],
    "buyer2": [
        "少年マンガ バトルもの 1〜5巻",
        "ピアノ楽譜 ジャズスタンダード",
        "スマホケース 手帳型 レザー ブラック",
        "スマホケース クリア 耐衝撃",
        "有線イヤホン カナル型 低音重視",
        "有線イヤホン マイク付き 通話対応",
        "腕時計 アナログ メタルバンド シルバー",
        "タオルセット バスタオル 大判 ブルー",
        "防災グッズ 手回しラジオライト",
        "防災グッズ 簡易トイレ 10回分",
        "ゴルフ用品 パター",
        "扇風機・ヒーター タワーファン スリム",
        "扇風機・ヒーター サーキュレーター 静音",
        "ベビー用品 ベビーモニター 見守りカメラ",
        "工具・DIY用品 ドライバーセット 精密",
    ],
    "buyer3": [
        "ゴルフボール 12個入り ホワイト 新品",
        "microSDカード 32GB Class10 スマホ・カメラ用",
        "達人に学ぶSQL徹底指南書 第2版",
        "折りたたみ傘 晴雨兼用 自動開閉 ワンタッチ",
        "抱っこ紐 腰ベルト付き 新生児対応 インサート付き",
        "有線イヤホン ハイレゾ対応 カナル型 リモコン付き",
    ],
}


class Api:
    def __init__(self):
        self.jar = CookieJar()
        self.opener = urllib.request.build_opener(
            urllib.request.HTTPCookieProcessor(self.jar)
        )

    def request(self, method, path, body=None, timeout=60):
        data = None
        headers = dict(UA)
        if body is not None:
            data = json.dumps(body).encode("utf-8")
            headers["Content-Type"] = "application/json"
        req = urllib.request.Request(
            API_BASE + path, data=data, headers=headers, method=method
        )
        try:
            with self.opener.open(req, timeout=timeout) as res:
                raw = res.read().decode("utf-8")
                return json.loads(raw) if raw else {}
        except urllib.error.HTTPError as e:
            raw = e.read().decode("utf-8", errors="replace")
            try:
                detail = json.loads(raw)
            except json.JSONDecodeError:
                detail = {"message": raw[:200]}
            raise RuntimeError(
                f"{method} {path} -> HTTP {e.code}: {detail.get('message', detail)}"
            ) from e


def get_json(url):
    """接続が途中で切れることがあるため再試行し、最後は curl にフォールバックする。"""
    last = None
    for _ in range(2):
        try:
            req = urllib.request.Request(url, headers=dict(UA), method="GET")
            with urllib.request.urlopen(req, timeout=60) as res:
                return json.loads(res.read().decode("utf-8"))
        except Exception as e:  # IncompleteRead / URLError 等
            last = e
            time.sleep(2)
    try:
        import subprocess
        out = subprocess.run(
            ["curl", "-s", "--retry", "3", "-A", UA["User-Agent"], url],
            capture_output=True, text=True, timeout=120,
        )
        return json.loads(out.stdout)
    except Exception:
        raise RuntimeError(f"GET {url} に失敗: {last}")


def fetch_all(status):
    items, cursor = [], None
    while True:
        url = API_BASE + f"/items?limit=50&saleStatus={status}"
        if cursor:
            url += "&cursor=" + urllib.parse.quote(cursor)
        data = get_json(url)
        items += data.get("items", [])
        cursor = data.get("nextCursor")
        if not cursor:
            return items


def public_detail(item_id):
    return get_json(API_BASE + f"/items/{item_id}")


def main():
    apply = "--apply" in sys.argv
    live = fetch_all("on_sale") + fetch_all("sold")
    by_title = {}
    for it in live:
        by_title.setdefault(it["title"], it)

    accounts = None
    if apply:
        if not ACCOUNTS_FILE.exists():
            print("エラー: seed_accounts.json がありません。seed を実行したディレクトリで実行してください。")
            return 1
        accounts = json.loads(ACCOUNTS_FILE.read_text(encoding="utf-8"))

    sessions = {}

    def session_for(buyer_key):
        if buyer_key not in sessions:
            api = Api()
            acc = accounts[buyer_key]
            api.request("POST", "/auth/login",
                        {"email": acc["email"], "password": acc["password"]})
            sessions[buyer_key] = api
        return sessions[buyer_key]

    mode = "適用" if apply else "ドライラン"
    print(f"=== sold 後追い購入 ({mode}) ===")
    total_bought = 0
    for buyer_key, titles in PLAN.items():
        subtotal = 0
        print(f"-- 購入者 {buyer_key} --")
        for title in titles:
            it = by_title.get(title)
            if it is None:
                print(f"  ? {title}: ライブに見つかりません")
                continue
            if it["saleStatus"] == "sold":
                print(f"  = {title}: 既に sold (スキップ)")
                continue
            price = it.get("salePrice") or it.get("basePrice")
            subtotal += price or 0
            if not apply:
                print(f"  - {title}: ¥{price:,} を購入予定")
                continue
            try:
                api = session_for(buyer_key)
                api.request("POST", "/orders", {
                    "itemId": it["id"],
                    "paymentMethod": "wallet_balance",
                    "pointsToUse": 0,
                    "shippingAddress": ADDRESS,
                })
                after = public_detail(it["id"])
                if after.get("saleStatus") == "sold":
                    print(f"  ✓ {title}: sold になりました")
                    total_bought += 1
                else:
                    print(f"  ! {title}: 注文は通ったが saleStatus={after.get('saleStatus')}")
            except RuntimeError as e:
                print(f"  × {title}: {e}")
            time.sleep(1)
        print(f"   小計 (表示価格ベース): ¥{subtotal:,}")
    if apply:
        print(f"\n完了: {total_bought} 件を sold にしました")
    else:
        print("\nドライランです。問題なければ --apply を付けて再実行してください。")
    return 0


if __name__ == "__main__":
    sys.exit(main())
