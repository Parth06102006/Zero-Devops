import unittest
from freeze import select


def row(name):
    return dict(
        name=name,
        repo="author/" + name,
        github_id=len(name),
        fork=False,
        sha="1" * 40,
        tree="2" * 40,
        path=".",
        probe="/",
        marker=name,
    )


class CohortTests(unittest.TestCase):
    def test_only_matching_dual_reference_can_count(self):
        a, b, c = [row(x) for x in ("one", "four", "seven")]
        refs = {
            r["name"]: {
                **r,
                "success": True,
                "build_ok": True,
                "local": {"ok": True, "marker": True, "status": 200},
                "cross": {"ok": True, "marker": True, "status": 200},
            }
            for r in (a, b, c)
        }
        refs["one"]["cross"] = {"ok": False, "marker": False, "status": 400}
        self.assertEqual(
            {r["name"] for r in select([a, b, c], refs, 2)}, {"four", "seven"}
        )
        refs["four"]["sha"] = "3" * 40
        with self.assertRaises(ValueError):
            select([a, b, c], refs, 2)

    def test_no_duplicates_or_short_cohort(self):
        r = row("app")
        with self.assertRaises(ValueError):
            select([r, {**r, "repo": "AUTHOR/APP"}], {}, 1)
        with self.assertRaises(ValueError):
            select([r], {}, 1)
