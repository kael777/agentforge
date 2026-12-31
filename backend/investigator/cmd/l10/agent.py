"""LangGraph controls the investigation. Go owns the tool registry and evidence."""
import json
import sys
from collections.abc import Callable
from typing import TypedDict

from langchain_core.tools import tool
from langgraph.graph import END, START, StateGraph


class State(TypedDict, total=False):
    run: int
    round: int
    tools: list[str]
    decision: str


class HostStop(Exception):
    """A budget, cancellation or policy stopped this trial."""


def build_graph(exchange: Callable[[dict], dict]):
    def request(state: State, node: str, **fields) -> dict:
        response = exchange({"run": state["run"], "node": node, **fields})
        if response == {"decision": "abort"}:
            raise HostStop
        return response

    def plan(state: State):
        number = state["round"] + 1
        result = request(state, "plan", round=number)
        tools = result.get("tools")
        if (not isinstance(tools, list) or not 1 <= len(tools) <= 2
                or not all(isinstance(t, str) and t for t in tools)):
            raise ValueError("invalid plan")
        return {"round": number, "tools": tools}

    @tool
    def run_checks(run: int, round: int, tools: list[str]) -> bool:
        """Execute the approved batch of read-only checks through the Go host."""
        if not 1 <= round <= 5 or not 1 <= len(tools) <= 2 or len(set(tools)) != len(tools):
            raise ValueError("invalid batch")
        reply = request({"run": run}, "tools", round=round, tools=tools)
        if reply != {}:
            raise ValueError("unexpected tool response")
        return True

    def tools(state: State):
        run_checks.invoke({key: state[key] for key in ("run", "round", "tools")})
        return {"tools": []}

    def review(state: State):
        result = request(state, "review", round=state["round"])
        if result.get("decision") not in ("replan", "stop"):
            raise ValueError("unknown decision")
        return {"decision": result["decision"]}

    graph = StateGraph(State)
    graph.add_node("plan", plan)
    graph.add_node("tools", tools)
    graph.add_node("review", review)
    graph.add_edge(START, "plan")
    graph.add_edge("plan", "tools")
    graph.add_edge("tools", "review")
    graph.add_conditional_edges("review", lambda s: s["decision"], {"replan": "plan", "stop": END})
    return graph.compile()


def exchange(frame):
    print(json.dumps(frame), flush=True)
    return json.loads(sys.stdin.readline(4096))


def main():
    graph = build_graph(exchange)
    print("ready", flush=True)
    for line in sys.stdin:
        task = json.loads(line)["run"]
        try:
            # Reuse the compiled graph, never the previous trial's state.
            graph.invoke({"run": task, "round": 0}, {"recursion_limit": 20})
        except HostStop:
            pass
        print(json.dumps({"run": task, "node": "done"}), flush=True)


if __name__ == "__main__":
    main()
