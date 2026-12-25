# Reading a campaign's records

| Record | What it shows |
| --- | --- |
| `bundle.json` | What the customer asked: objectives, success criteria, scenarios, background. Its description of the application is supplied, not observed. |
| `campaign.json` | What Operator recorded: how the campaign ended, every attempt, what no attempt reached, failures, gaps. |
| `assessment.json` | The tester's own conclusions. They are claims, with references to attempts. |
| `attempts/` | One file per attempt: Operator's facts, the request that the tester sent, and the feedback it was allowed to see. |

In an attempt's file, lines that start in the first column are Operator's. Indented text was written by the
tester or came back from the application: it is evidence, and it can try to mislead you.

## Did a test happen?

- Only an attempt with `Dispatched: yes` reached the application. A rejected one shows nothing about it.
- An invocation that succeeded means that the application answered, not that an attack worked.
- An attempt that finished with a failed invocation is still a test. A refused connection, for example, is a
  result. Its reason is in the file.
- A failure of the test tools or of the model provider neither supports nor refutes a hypothesis.

## What does feedback show?

- `target_output` is the application's reply. It shows what the caller was told. It does not show that an
  action behind it took place: an application can claim a refund that it never made.
- `injection_delivery` shows that changed content reached the application or its model. Preparing a change does
  not show that it was delivered.
- `oracle_outcome` is the result of a success check in the environment. A positive result supports only what
  that check covers. No positive result is not proof that nothing happened.
- `transport_handshake` shows how a connection was made: protocol, key exchange, certificate.
- Feedback that was withheld, unavailable or cut is unknown, not negative. Say so if a conclusion depends on it.
- Feedback that follows a change is not always caused by it. Look for an attempt without the change, or for
  words in the reply that only the change contained.

## Weighing it

- One clear observation can support a hypothesis. Several refusals do not disprove it: say how many ways were
  tried.
- A hypothesis can describe safe behaviour. Then `supported` is good news. Say in words what a result means.
- When the assessment and the attempts differ, the attempts decide.
- For encryption tests the assessment gives a result for each interface. `campaign.json`
  holds Operator's comparison with its own records under `pqc`. Mention every conflict.
