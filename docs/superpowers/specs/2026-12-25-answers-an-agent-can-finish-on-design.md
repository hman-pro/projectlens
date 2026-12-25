# Answers an agent can finish on

Date: 2026-12-25. Status: approach A chosen on 2026-12-25. It changes the answer
format of every MCP tool, so it goes through Spec Kit; this document is its input.

## Why

An agent using Lens on a real rewrite found most facts, but needed too many calls and could not see
some facts at all. Two causes are in how Lens answers, not in what it knows.

1. **Every tool sends the answer twice, and the two halves differ.** The text and the structured JSON
   hold different facts. Claude Code gives its model only the JSON (checked 2026-12-25 with a probe
   server that returned a different word in each half). Other clients may show only the text.

   | Only in the text | Only in the JSON |
   |---|---|
   | Saved knowledge attached to a symbol or package | The full description (the text cuts it to one line) |
   | Diff excerpts of `get_change_history` | Trust class of each caller and callee |
   | | A score that separates direct from second-level callers |

   So the knowledge layer does not reach Claude Code unless the agent searches for it. The JSON
   is also 2 to 5 times longer than the text for symbol and code questions: 30,089 against 6,033
   characters for one large function.
2. **Facts an agent needs next are missing from both halves:** the source of the symbol, and a statement
   of what the callers list does not cover.

## Goals

- Each fact reaches the agent whichever half its client shows.
- `get_symbol_context` on one function answers "what does it do and who calls it" in one call.
- An empty or partial list says so.
- Answers get shorter, not longer.

Not in scope: new facts in the index (callers across projects, users of a type, registrations).

## Approaches

**A. One text answer; JSON on request (chosen).** Tools return compact text that holds every fact.
`format: "json"` returns the structured payload for scripts and tests. Every client shows the same
thing, and there is one answer to keep correct. Cost: a deliberate contract break; the skill and docs
change, and tests that read the payload pass the argument.

**B. Keep both halves and make them equal.** No break. Cost: each new fact is written twice and can
drift apart again, and Claude Code keeps paying for the longer half.

**C. JSON only.** One answer too, but the longest, and hard to read in clients that show it to people.

## Design (with A)

1. **Description:** in full for the symbol asked about, C# XML tags removed; first sentence in lists.
2. **Source:** `get_symbol_context` shows the source of a function, method or constructor, up to 120
   lines, then the line range that was left out. For a type it lists the members with their lines. The
   text comes from the stored chunk, so it matches the indexed commit. Credential-shaped text is masked
   with the existing `httpeval` redactor.
3. **Callers and callees:** two groups, "direct" and "through one other call", with the trust class where it
   is not `extracted`.
4. **What is not covered:** for C# and Python, one line naming the kinds of call that are not indexed. It
   appears whenever calls are listed or the list is empty, and `callers: none found` is always written out.
5. **Knowledge and diffs** stay in the text and are added to the JSON.
6. **Long answers:** when a list is cut, the answer gives the full count and how to get the rest.

## Tests

- A key-set test per tool pins the JSON shape under `format: "json"`.
- For each tool, a test fails when a fact in the payload is missing from the text.
- A masked credential in a function body does not reach the answer.
- The benchmark is run before and after: correct facts, wrong claims, tokens and calls per question.

## Left to the plan

The exact text layout, whether the 120-line limit is an argument, and whether Codex shows the text,
the JSON or both.
