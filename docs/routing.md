# Routing

Switchboard routes in three levels. Each level keeps the one below as its fallback.

| Level | How it decides | When |
| --- | --- | --- |
| 1. Rules | Keywords in the task, file types, prompt length, plus a default agent | Now (`internal/router`) |
| 2. Classifier | A cheap model labels the task (type, difficulty, files touched); rules map labels to agents | Next |
| 3. Learned router | Embed the prompt, pick the agent whose nearest past tasks scored best | After 50 to 100 scored runs |

## How a run is scored

Each run in the outcome log records: task, agent, reason, whether tests ran and passed,
agent errors, whether you kept the diff, duration and cost. Tests passing is the main
signal; kept-or-dropped and cost break ties.

## Measuring the router

Keep a fixed set of tasks with known answers, run both agents on each, and report how
often the router's pick matches the better result.
