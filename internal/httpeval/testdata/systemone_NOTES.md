# `/v1/systemone` recording notes (autotrust-jev:9b)

Recorded 2026-12-07 against Ollama 0.40.21 on an Apple-silicon Mac. The model needs Apple's MLX
runtime: on a Linux CUDA host `pull` fails with `this model requires MLX support, but the MLX
runtime is not available`.

Request (`systemone_choice_request.json`): `{model, state, questions}`. A `choice` question is
`{type: "choice", instructions, criteria}` where `criteria` is an object mapping each option name
to its description. A `criteria` that is not an object, or has a single option, is rejected
(HTTP 400).

Option count: the model limits a `choice` to a number of options, answered HTTP 400
`question 0: AutoTrust decision choice requires 2–16 options` outside it. `autotrust-jev:9b`: 2–16
(measured with 21 options); model pages give `nimble` 2–26 and `tev1` 2–24 (trained range). The
endpoint itself allows up to 255 ("the option limit depends on the model").

Response (`systemone_choice_response.json`): `answers.<question>.choice` is the chosen option
name, `answers.<question>.probabilities` maps every option to its probability (they sum to ~1),
`answers.<question>.confidence` is a separate scalar (not the chosen option's probability).
Use `probabilities[choice]` for calibration.

Errors: HTTP 400 with `{"error": "..."}` (`systemone_error_response.json`: unknown question
type). Unknown model: HTTP 404 `{"error":"model '<name>' not found"}`. Unknown route on an older
Ollama: HTTP 404 body `404 page not found` (plain text) → unavailable.

Latency: ~4 s for the first call (model load), sub-second after on an M-series Mac.
