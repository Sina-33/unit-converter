"""Deterministic computation tools.

An LLM doing arithmetic in its head is a well-known source of confident errors,
and business missions do arithmetic constantly: uptime percentages, credit
calculations, contract totals. This evaluator is deliberately not `eval`: it
walks a restricted AST, so there is no path from model output to arbitrary code
execution.
"""

from __future__ import annotations

import ast
import datetime as dt
import math
import operator
from typing import Annotated

from langchain_core.tools import tool

from agentos_agent.tools.registry import ToolRegistry, ToolSpec

CALCULATOR_SPEC = ToolSpec(
    name="calculator",
    description=(
        "Evaluate an arithmetic expression exactly. Use this for any calculation that "
        "will appear in your output rather than computing it yourself. Supports + - * / "
        "// % **, parentheses, and the functions abs, round, min, max, sqrt, log, floor "
        "and ceil."
    ),
    permission=None,
    timeout_seconds=5.0,
    tags=("compute",),
)

TODAY_SPEC = ToolSpec(
    name="current_date",
    description=(
        "Return today's date in ISO format (UTC). Use this instead of assuming the "
        "current date when assessing whether something is expired, overdue or current."
    ),
    permission=None,
    timeout_seconds=5.0,
    tags=("compute",),
)

_BINARY = {
    ast.Add: operator.add,
    ast.Sub: operator.sub,
    ast.Mult: operator.mul,
    ast.Div: operator.truediv,
    ast.FloorDiv: operator.floordiv,
    ast.Mod: operator.mod,
    ast.Pow: operator.pow,
}
_UNARY = {ast.UAdd: operator.pos, ast.USub: operator.neg}

_FUNCTIONS = {
    "abs": abs,
    "round": round,
    "min": min,
    "max": max,
    "sqrt": math.sqrt,
    "log": math.log,
    "log10": math.log10,
    "floor": math.floor,
    "ceil": math.ceil,
}

#: Caps on exponentiation. Without them, `9**9**9` is a trivially reachable
#: denial of service from a single model-produced expression.
MAX_EXPONENT = 1000
MAX_BASE = 10**12


class CalculationError(ValueError):
    """Raised for an expression that is malformed or not permitted."""


def evaluate(expression: str) -> float | int:
    """Evaluate an arithmetic expression over a restricted AST."""
    if len(expression) > 500:
        raise CalculationError("Expression is too long.")
    try:
        tree = ast.parse(expression, mode="eval")
    except SyntaxError as exc:
        raise CalculationError(f"{expression!r} is not a valid expression.") from exc
    return _eval_node(tree.body)


def _eval_node(node: ast.AST) -> float | int:
    if isinstance(node, ast.Constant):
        if isinstance(node.value, bool) or not isinstance(node.value, (int, float)):
            raise CalculationError("Only numeric literals are allowed.")
        return node.value

    if isinstance(node, ast.BinOp):
        op = _BINARY.get(type(node.op))
        if op is None:
            raise CalculationError("That operator is not supported.")
        left, right = _eval_node(node.left), _eval_node(node.right)
        if isinstance(node.op, ast.Pow) and (
            abs(right) > MAX_EXPONENT or abs(left) > MAX_BASE
        ):
            raise CalculationError("Exponentiation operands are too large.")
        if isinstance(node.op, (ast.Div, ast.FloorDiv, ast.Mod)) and right == 0:
            raise CalculationError("Division by zero.")
        return op(left, right)

    if isinstance(node, ast.UnaryOp):
        op = _UNARY.get(type(node.op))
        if op is None:
            raise CalculationError("That operator is not supported.")
        return op(_eval_node(node.operand))

    if isinstance(node, ast.Call):
        # Only bare names from the allowlist: no attribute access, so there is
        # no route to __builtins__ or any module.
        if not isinstance(node.func, ast.Name) or node.func.id not in _FUNCTIONS:
            raise CalculationError("Only the documented math functions are available.")
        if node.keywords:
            raise CalculationError("Keyword arguments are not supported.")
        return _FUNCTIONS[node.func.id](*[_eval_node(a) for a in node.args])

    raise CalculationError("That expression form is not permitted.")


def build_compute_tools(registry: ToolRegistry) -> None:
    @tool(CALCULATOR_SPEC.name, description=CALCULATOR_SPEC.description)
    async def calculator(
        expression: Annotated[str, "An arithmetic expression, e.g. '(1 - 0.999) * 24 * 30'."],
    ) -> str:
        try:
            result = evaluate(expression)
        except CalculationError as exc:
            return f"Could not evaluate {expression!r}: {exc}"
        except (OverflowError, ValueError) as exc:
            return f"Could not evaluate {expression!r}: {exc}"
        return f"{expression} = {result}"

    @tool(TODAY_SPEC.name, description=TODAY_SPEC.description)
    async def current_date() -> str:
        return dt.datetime.now(dt.UTC).date().isoformat()

    registry.register(CALCULATOR_SPEC, calculator)
    registry.register(TODAY_SPEC, current_date)
