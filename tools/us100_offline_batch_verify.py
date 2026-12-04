"""Adjudicate the eight activities from an existing offline run; never install or launch."""

import argparse
from collections import Counter
from pathlib import Path
import hashlib
import json


STOCK_EXECUTABLE = "5d276d08faca85a19846ea7e595e999316440bec97e4476239b117740f662931"
OUT_OF_SCOPE_SKIPS = {
    ("dfolan/cmd/wireprobe", "TestAuctionPilotGatewayProcess"): "subprocess entry, not an activity regression",
    ("dfolan/internal/storage", "TestSiroccoHardClearHandoffFromPVF"): "optional original raid archive, outside these eight activities",
}
ACTIVITIES = {
    "513": (("TestSpacetimeNativeFinaleRouteAndRealBoxGrant", "TestSpacetimeWelcomeMiningSuppliesOriginalAccountTicket",
             "TestSpacetimeWelcomeWeeklyHistoryToOriginalBoxes"),
            "Stock entry/settlement and native drop pacing; Lakesis issuance and original account histories remain unavailable."),
    "651": (("TestHalloweenEarnedTicketRunsBothForestsAndExchanges",),
            "Native window/play, field spawn density and drops are not captured."),
    "618": (("TestLotusNativeNormalCandidate", "TestLotusInfiniteWorldLabThroughActiveDispatcher", "TestLotusRankHTTPUsesOwnedSeasonRows"),
            "Stock mode 2 remains blocked; verify results/ranking only with the separately matched lab EXE."),
    "617": (("TestCombinedLegacyPreviewClockAndPixelWorldDispatch", "TestPixelWorldObservedMaterialSettlesOnceAndSurvivesReconnect",
             "TestPixelStockKillRewardQueuesAndCollectsOneOrdinaryMail", "TestPixelWorldFatiguePotionNative507",
             "TestPixelMaterialVendorCommitsStarterPurseAndInventory", "TestCombinedLegacyPreviewWorldMailboxSixSources"),
            "Stock first-open, live movement/hits/pickup and original limited-mission record ID are unresolved."),
    "612": (("TestSummerAttendanceNativeFlow",),
            "Actual window/signing, mail rendering and original optimal-level rules are unverified."),
    "4165": (("TestWisdomEarnedEconomyFundsOriginalEntry", "TestWisdomWorldGateNativeCandidate"),
             "Real room crossing, waves/ANI hit producer, loot odds, mail notices and wallet visuals remain."),
    "516": (("TestAradRoyalV224RosterSelectorAndReadback", "TestAradClaimStatusIsPreparedInsideTheOutboxCommit",
             "TestCombinedLegacyPreviewWorldMailboxSixSources"),
            "Original login baseline/HUD and legitimate season/entitlements are unresolved; UI frames 44/45 need rendering."),
    "802": (("TestBlitzV224RosterSelectionAndScopedOpenReadback", "TestBlitzNativeLevelClaimAndAtomicStatus",
             "TestCombinedLegacyPreviewWorldMailboxSixSources"),
            "Original login baseline/HUD, legitimate season and actual mail/Chinese rendering must still be checked."),
}
R77_REPLAY = {
    "617": ("TestPixelWorldPlayerKOIsWitnessedAndCannotPayAKill",
            "TestPixelNativeEventQueryEncryptedFrameLongAction"),
    "618": ("TestLotusLabLoopbackSocketMustMatchTheActualPeerImage",),
    "4165": ("TestWisdomEarnedEconomyFundsOriginalEntry/source_arcade_order_and_native_fixed_actor_confirmation",),
}
R77_PREFLIGHT = ("candidate_pixel_witnessed_ko", "candidate_wisdom_witnessed_wave_ack",
                 "lotus_mode2_requires_local_peer_image")
SUMMER_NPK = "sprite_interface2_event_210722_summer.NPK"


def read(path):
    return json.loads(path.read_text(encoding="utf-8-sig"))


def fingerprint(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def verify(args):
    prev = read(args.paired_receipt)
    suite, packages, counts = {}, {}, Counter()
    with args.tests.open(encoding="utf-8-sig") as f:
        for line in f:
            row = json.loads(line)
            action, package = row.get("Action"), row.get("Package")
            if action not in ("pass", "fail", "skip"):
                continue
            test = row.get("Test")
            if test is None:
                packages[package] = action
                continue
            suite[(package, test)] = action
            if action != "pass":
                counts[action] += 1
            elif test.startswith("Test"):
                counts["sub" if "/" in test else "top"] += 1
    skipped = {test for test, action in suite.items() if action == "skip"}
    if (packages.get("dfolan/cmd/wireprobe") != "pass" or "fail" in packages.values() or counts["fail"]
            or skipped - OUT_OF_SCOPE_SKIPS.keys()):
        raise ValueError("offline suite failed or unexpectedly skipped a test")
    matrix = {}
    for event, (required, pending) in ACTIVITIES.items():
        if args.require_r77_installed:
            required += R77_REPLAY.get(event, ())
        if any(suite.get(("dfolan/cmd/wireprobe", test)) != "pass" for test in required):
            raise ValueError(f"missing named activity test pass: {event}")
        matrix[event] = {"offline_test_cases": required, "offline_cases_passed": True, "runtime_pending": pending}

    checks = {}
    for lab, path in ((False, args.standard), (True, args.lab)):
        r = read(path)
        required = ("candidate_pixel_open", "candidate_pixel_mission_mail", "candidate_pixel_fatigue_potion",
                    "candidate_welcome_mining_mail", "candidate_wisdom_quest_mail",
                    "candidate_summer_native_window", "candidate_wisdom_arcade_evidence")
        if args.require_r77_installed:
            required += R77_PREFLIGHT
        if (r.get("mode") != "legacy_batch_preflight_only" or r.get("listeners_started") is not False
                or r.get("all_eight_native_complete") is not False or r.get("gameplay_verified") is not False
                or r.get("candidate_lotus_infinite_lab") is not lab or not all(r.get(k) is True for k in required)):
            raise ValueError(f"not a valid {'lab' if lab else 'standard'} offline preflight")
        if (r["client_receipt"] != prev["client"]["path"] or r["candidate_pass_mail_sources"] != 2
                or not r.get("source") or checks and r["source"] != checks["standard"]["source"]):
            raise ValueError("split client/source or missing pass archive")
        checks["lab" if lab else "standard"] = r

    expected = {key: spec["sha256"] for key, spec in prev["combined_client_files"].items()}
    if len(expected) != 4:
        raise ValueError("client bundle must contain exactly four files")
    files = {}
    for key, spec in prev["combined_client_files"].items():
        staged = Path(spec["path"]).resolve(strict=True)
        if fingerprint(staged) != expected[key]:
            raise ValueError(f"staged client artifact drift: {key}")
        installed = args.client_root / key
        installed_sha = fingerprint(installed) if installed.is_file() else None
        files[key] = {"staged": str(staged), "expected_sha256": expected[key],
                      "installed_sha256": installed_sha, "installed_matches": installed_sha == expected[key]}
    audit = read(args.xui)
    images = audit["images"]
    supplement = images["interface2/ui/aradpass/us100_legacy516_mission_row.img"]
    if (audit.get("rendering_verified") is not False or audit.get("client_sha256") != expected["Script.pvf"]
            or set(audit["xuis"]) != set(ACTIVITIES) or audit["missing_in_readable_packs"]
            or supplement["frames"] != [0, 1] or len(supplement["owners"]) != 1
            or supplement["owners"][0].get("transparent")
            or any(not o.get("pixel_decoder") or o.get("out_of_range") or o.get("invalid")
                   for img in images.values() for o in img["owners"])):
        raise ValueError("mismatched XUI or invalid audited frame")
    exe = fingerprint(args.client_root / "DFO.exe")
    installed_all_four = all(x["installed_matches"] for x in files.values())
    if args.require_r77_installed and (
            not installed_all_four or exe != STOCK_EXECUTABLE
            or audit.get("readback") != "matching_installed_pvf_pass_and_replacement_atlas"
            or audit.get("verified_installed_npk_replacements") != {SUMMER_NPK: expected["ImagePacks2/" + SUMMER_NPK]}
            or audit.get("simulated_stock_npk_replacements") != {}
            or audit.get("unrecognized_img_attributes") != []
            or audit.get("unreadable_npks") != []):
        raise ValueError("client coverage, resource readback or stock EXE mismatch")
    return {"offline_matrix": matrix, "test_counts": {"top": counts["top"], "sub": counts["sub"],
                "skipped": counts["skip"], "failed": counts["fail"],
                "out_of_scope_skips": {f"{p}/{t}": OUT_OF_SCOPE_SKIPS[p, t] for p, t in sorted(skipped)}}, "preflight_modes": checks,
            "client_coverage": {"installed_all_four": installed_all_four, "files": files,
                                "installed_executable_sha256": exe, "expected_stock_executable_sha256": STOCK_EXECUTABLE,
                                "installed_executable_matches_stock": exe == STOCK_EXECUTABLE,
                                "raw_client_files_not_written": True},
            "visual_static": {"xuis": sum(audit["xuis"].values()), "images": len(images),
                              "frame_pairs": sum(len(x["frames"]) for x in images.values()),
                              "pass_516_slots": {"44": 0, "45": 1}, "rendering_verified": False},
            "listeners_started": False, "gameplay_verified": False, "all_eight_native_complete": False}


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    for name in ("paired-receipt", "tests", "standard", "lab", "client-root", "xui", "out"):
        ap.add_argument("--" + name, required=True, type=Path)
    ap.add_argument("--require-r77-installed", action="store_true",
                    help="Require the post-cover snapshot, actual installed atlas readback and new paired tests.")
    opts = ap.parse_args()
    result = verify(opts)
    with opts.out.open("x", encoding="utf-8", newline="\n") as fh:
        json.dump(result, fh, indent=2, ensure_ascii=False)
        fh.write("\n")
    print(f"Offline matrix: {len(result['offline_matrix'])} activities / {result['test_counts']}; no gameplay claims")
