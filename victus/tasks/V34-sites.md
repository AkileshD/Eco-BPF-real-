# V34 — The page Sites on real joules

_Created by the Mac for S49. After creation only the Victus edits this file (fixes to commands or pass criteria). Status and results: `state/victus.md`; raw logs: `victus/results/`._

Run after V32, which checks the numbers behind this page (and says how to get Caddy). S49 draws them on the dashboard: every page is a block, as wide as it is asked for and as high as one request costs. It was checked with **mock watts** only. Real watts, a projector and other people's eyes are missing. About 5 minutes, by hand.

## 1. Start everything

```sh
make build demo loadgen
sudo -v
sudo bin/ecobpf serve -requests > /tmp/serve.out 2>&1 &      # stop the installed service first (V28)
bin/oncampus > /tmp/oncampus.out 2>&1 &
cat > /tmp/Caddyfile <<'EOF'
{
	admin off
	auto_https disable_redirects
}
http://127.0.0.1:8081, http://shop.localhost:8081 {
	reverse_proxy 127.0.0.1:8080
}
http://docs.localhost:8081 {
	root * docs
	file_server browse
}
EOF
caddy run --config /tmp/Caddyfile --adapter caddyfile > /tmp/caddy.out 2>&1 &
sleep 3
bin/loadgen -url http://127.0.0.1:8081 -duration 10m -rate 40 > /tmp/loadgen.out 2>&1 &
timeout 600 bash -c 'while sleep 0.05; do curl -s -o /dev/null http://docs.localhost:8081/sampler-proposal.md; done' &
sleep 60
node web/pages_test.js http://127.0.0.1:7070 any | grep -A 1 '^#sites'      # if node is installed
```

## 2. Look at it

Open `http://127.0.0.1:7070/#sites` (or press `5`), here or over `ssh -L 7070:127.0.0.1:7070 victus`.

1. **The headline** names one page of `127.0.0.1:8081`, its watts, and the watts of the whole processor. No "Mock" in the header.
2. **The numbers are the ones in the terminal.** Right after a look at the page: `bin/ecobpf requests -window 1m -n 3`. The page in the headline is the first one of `oncampus`. Its joules there and under `caddy`, added up and divided by 60, are the watts in the headline within 5%.
3. **Both sites have their own blocks,** and Caddy and On Campus are both in "Where is it burned?". A third site, `127.0.0.1:7070`, is EcoBPF itself, because the open dashboard asks it every second.
4. **Twice the load.** Write down what one request of the page in the headline costs, then:
   ```sh
   pkill loadgen; bin/loadgen -url http://127.0.0.1:8081 -duration 10m -rate 80 > /tmp/loadgen.out 2>&1 &
   ```
   After a minute the pages of `127.0.0.1:8081` are asked for about twice as often (1.7 to 2.2 times in the cloud), and one request costs about the same as before. **Only real watts can show that:** with mock watts one request cost half as much, because the made-up total does not grow with the load. Write down the second number too. If they differ by more than a third, say so in the log: a busier processor can really need less per request, and that belongs in the paper.
5. **Click** a block, a site and "show all". Then the list: sort it by "One request".
6. **The projector:** every name on the page can be read from the last row.

**Pass:** every step as described. Save a screenshot of steps 1 and 4 in the run's folder in `victus/results/` (for the paper and the review).

Record in `state/victus.md`: the headline word for word, "What is for no page?", both costs of step 4, and every name or sentence that reads wrong.

Stop it all: `sudo pkill -INT -f 'bin/ecobpf serve'; pkill caddy; pkill oncampus; pkill loadgen; pkill -f docs.localhost`.

**Where a fix goes:** the picture → `web/static/page-sites.js`; the names and what is grouped → `web/static/sites.js` (tested in `web/logic_test.js`); the numbers → `internal/api/`.
