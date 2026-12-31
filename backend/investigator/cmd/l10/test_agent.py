"""Exercise graph routing independently of the Go evaluator."""
import unittest

from agent import HostStop, build_graph


class GraphTests(unittest.TestCase):
    def test_conditional_edges_and_fresh_state(self):
        calls = []

        def exchange(frame):
            calls.append(frame)
            if frame["node"] == "plan":
                return {"tools": ["scrape_status", "http_overview"]}
            if frame["node"] == "review":
                return {"decision": "stop" if frame["round"] == 3 else "replan"}
            return {}

        graph = build_graph(exchange)
        for task in (1, 2):
            calls.clear()
            state = graph.invoke({"run": task, "round": 0})
            self.assertEqual(state["decision"], "stop")
            self.assertEqual([c["node"] for c in calls], ["plan", "tools", "review"] * 3)
            self.assertEqual([c["round"] for c in calls], [1]*3 + [2]*3 + [3]*3)
            self.assertTrue(all(c["run"] == task for c in calls))
            for call in calls[1::3]:
                self.assertEqual(call["tools"], ["scrape_status", "http_overview"])

    def test_abort_does_not_dispatch(self):
        calls = []

        def abort(frame):
            calls.append(frame)
            return {"decision": "abort"}

        with self.assertRaises(HostStop):
            build_graph(abort).invoke({"run": 1, "round": 0})
        self.assertEqual(len(calls), 1)

    def test_invalid_transition(self):
        for reply in ({}, {"tools": []}, {"tools": ["one", "two", "three"]}):
            with self.assertRaises(ValueError):
                build_graph(lambda _: reply).invoke({"run": 2, "round": 0})

    def test_unbounded_replan_is_stopped(self):
        from langgraph.errors import GraphRecursionError

        def never_stop(frame):
            return {"plan": {"tools": ["db_pool"]}, "tools": {}, "review": {"decision": "replan"}}[frame["node"]]

        graph = build_graph(never_stop)
        # Exercise each limit separately. At 20 graph steps the five-round tool guard fires first.
        with self.assertRaises(GraphRecursionError):
            graph.invoke({"run": 1, "round": 0}, {"recursion_limit": 8})
        with self.assertRaisesRegex(ValueError, "invalid batch"):
            graph.invoke({"run": 2, "round": 0}, {"recursion_limit": 20})

    def test_duplicate_checks_never_reach_host(self):
        def exchange(frame):
            self.assertEqual(frame["node"], "plan")
            return {"tools": ["db_pool", "db_pool"]}

        with self.assertRaises(ValueError):
            build_graph(exchange).invoke({"run": 1, "round": 0})


if __name__ == "__main__":
    unittest.main()
