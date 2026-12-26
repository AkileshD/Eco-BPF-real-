# V33 — A model suggests a fix

_Created by the Mac for S40. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V24 (lab mode). `ecobpf-lab -suggest FUNCTION` lets a language model write a patch and then compares it in lab mode. The cloud tried it with **mock watts**. Here it needs real joules, for one suggestion that helps and for one that may not.

The model stays on the Mac, so the Victus downloads nothing:

1. On the Mac: `ollama serve` (or open the Ollama app). Then `ssh -R 11434:127.0.0.1:11434 USER@VICTUS`. While this login is open, the Victus reaches the Mac's model.
2. In that login, in this repository:

```sh
make build lab
sudo bin/ecobpf serve >/tmp/v33-serve.txt 2>&1 &
mkdir -p victus/results/v33
for f in "search.rankNaive search=1 40" "report.buildRowByRow report=1 4"; do
	set -- $f
	bin/ecobpf-lab -suggest $1 -mix $2 -rate $3 -runs 5 -tries 5 -yes -o victus/results/v33/$1.patch \
		>victus/results/v33/$1.txt 2>victus/results/v33/$1-talk.txt
	echo "$1: exit $?"
done
```

It takes about 15 minutes. Stop the agent at the end. If the Mac is not there, run the patch that the cloud got from the model: `bin/ecobpf-lab -mix report=1 -rate 4 -runs 5 internal/advisor/testdata/report.buildRowByRow.patch` (never use it in the app: it keeps attendance in memory for good).

Pass when:
- For at least one function there is a table with the joules per request before and after, and "It answers the pages we compared in the same way."
- The joules are real: the text has no line about mock watts.
- After the last answer, `ollama ps` on the Mac shows no model.

A suggestion that does not help is a result too: write it down. If no suggestion works, that is also a result: copy the last lines of the `-talk.txt` file.

Record in `state/victus.md`, for each function: mJ per request of both copies with the range of the five runs, how many tries the model needed, and in one sentence what it changed.
