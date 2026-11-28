# Worker HTTP campaign

50/50 terminal records; 0 not measured. **43 dual HTTP successes**. Final rate: 86.0%.

Only an unchanged image command returning final 2xx plus the declared marker locally and from a separate container counts. Source acquisition, pushes and load testing are outside scope. Worker times include preparation/build/archive export; image size is Docker inspect size, separate from exported archive bytes. All verification is queue-free and non-production.

Stages: {"build-failed": 3, "http-pass": 43, "prepare-failed": 3, "startup-no-listener": 1}.

| Repository | Outcome | Template | Worker s | Image MiB | Local HTTP | Cross HTTP | Cross ms |
|---|---|---|---:|---:|---:|---:|---:|
| Piyush0000/Mathopia | http-pass | dynamic/Dockerfile.nextjs.tmpl | 237.93 | 853.95 | 200 | 200 | 10.22 |
| hiteshchoudhary/dom-project-chaiaurcode | http-pass | static/Dockerfile.html.tmpl | 9.66 | 58.71 | 200 | 200 | 2.34 |
| exploring-solver/Influencer-Marketing-Website | prepare-failed | static/Dockerfile.html.tmpl | 0.40 | — | — | — | — |
| Piyush0000/MTI_rentals_website | http-pass | dynamic/Dockerfile.nextjs.tmpl | 207.90 | 847.30 | 200 | 200 | 14.94 |
| aryan29gupta/Focusly | http-pass | static/Dockerfile.vite.tmpl | 58.10 | 175.11 | 200 | 200 | 23.43 |
| hiteshchoudhary/golang | http-pass | dynamic/Dockerfile.go.tmpl | 52.71 | 14.10 | 200 | 200 | 2.49 |
| kampaitees/Fashion-Design-drawn-on-Canvas-classifier | http-pass | static/Dockerfile.html.tmpl | 9.48 | 58.72 | 200 | 200 | 2.55 |
| AdityaKumar2028/to-do-list | http-pass | static/Dockerfile.html.tmpl | 8.87 | 58.71 | 200 | 200 | 2.35 |
| Piyush0000/evoc_website | build-failed | dynamic/Dockerfile.nextjs.tmpl | 182.87 | — | — | — | — |
| praneel1/clockapp | http-pass | static/Dockerfile.html.tmpl | 9.85 | 58.71 | 200 | 200 | 2.50 |
| AdityaKumar2028/CINE-Pilot | http-pass | static/Dockerfile.vite.tmpl | 64.20 | 179.30 | 200 | 200 | 5.73 |
| Raghav-45/skycast | build-failed | dynamic/Dockerfile.nextjs.tmpl | 119.72 | — | — | — | — |
| aryan29gupta/Portfolio | http-pass | static/Dockerfile.vite.tmpl | 46.97 | 176.73 | 200 | 200 | 5.75 |
| aryan29gupta/Rock-Paper-Scissors | http-pass | static/Dockerfile.html.tmpl | 8.64 | 58.86 | 200 | 200 | 2.33 |
| AdityaKumar2028/Weather-app | prepare-failed | static/Dockerfile.html.tmpl | 0.18 | — | — | — | — |
| AmanPurohit73/blog | http-pass | dynamic/Dockerfile.nextjs.tmpl | 230.62 | 837.42 | 200 | 200 | 7.94 |
| AmanPurohit73/Movie-Search | http-pass | static/Dockerfile.vite.tmpl | 82.85 | 177.11 | 200 | 200 | 5.35 |
| AdityaKumar2028/Rock-Paper-and-Scissors-game | http-pass | static/Dockerfile.html.tmpl | 8.89 | 58.71 | 200 | 200 | 2.33 |
| exploring-solver/LanfInfo_tailwind | http-pass | static/Dockerfile.html.tmpl | 10.70 | 62.81 | 200 | 200 | 3.42 |
| kampaitees/Rock-Paper-Scissors | http-pass | static/Dockerfile.html.tmpl | 8.89 | 60.60 | 200 | 200 | 2.37 |
| Ashwani1405/GPAPAGLUU | http-pass | static/Dockerfile.html.tmpl | 8.51 | 58.76 | 200 | 200 | 2.77 |
| srishtiraghava/business-card | http-pass | static/Dockerfile.html.tmpl | 10.16 | 58.71 | 200 | 200 | 2.95 |
| praneel1/tinder4dogs | http-pass | static/Dockerfile.vite.tmpl | 41.61 | 174.92 | 200 | 200 | 5.38 |
| aryan29gupta/Event-Management | http-pass | static/Dockerfile.vite.tmpl | 54.59 | 179.32 | 200 | 200 | 6.16 |
| hiteshchoudhary/getHelloWorldweb | http-pass | dynamic/Dockerfile.nextjs.tmpl | 268.40 | 670.36 | 200 | 200 | 8.70 |
| hiteshchoudhary/lcodev | http-pass | static/Dockerfile.html.tmpl | 9.59 | 59.86 | 200 | 200 | 2.86 |
| AmanPurohit73/Weather | http-pass | static/Dockerfile.html.tmpl | 8.70 | 58.82 | 200 | 200 | 2.38 |
| arpan-lol/ContentSection-TheIntuitionBlog | http-pass | static/Dockerfile.html.tmpl | 8.64 | 58.72 | 200 | 200 | 2.60 |
| hiteshchoudhary/web-dev-21 | http-pass | static/Dockerfile.html.tmpl | 10.58 | 58.72 | 200 | 200 | 7.98 |
| Piyush0000/Jewellery_Upfront | http-pass | dynamic/Dockerfile.nextjs.tmpl | 171.97 | 779.25 | 200 | 200 | 10.66 |
| Roshan-anand/sketchy_io | http-pass | static/Dockerfile.vite.tmpl | 88.78 | 175.35 | 200 | 200 | 5.72 |
| mdn/beginner-html-site-styled | http-pass | static/Dockerfile.html.tmpl | 9.26 | 58.76 | 200 | 200 | 3.35 |
| srishtiraghava/Northpeak-Digital | http-pass | static/Dockerfile.vite.tmpl | 47.95 | 174.95 | 200 | 200 | 6.97 |
| Raghav-45/SlidingImageTrack | http-pass | static/Dockerfile.html.tmpl | 9.18 | 58.72 | 200 | 200 | 2.48 |
| AmanPurohit73/TicTacToe | http-pass | static/Dockerfile.html.tmpl | 8.91 | 58.71 | 200 | 200 | 4.08 |
| AmanPurohit73/News-Chronicle | http-pass | dynamic/Dockerfile.nextjs.tmpl | 216.73 | 839.64 | 200 | 200 | 10.92 |
| Piyush0000/portfolio | http-pass | dynamic/Dockerfile.nextjs.tmpl | 487.79 | 1433.49 | 200 | 200 | 55.00 |
| AmanPurohit73/Password_Generator | http-pass | static/Dockerfile.html.tmpl | 9.88 | 58.72 | 200 | 200 | 2.50 |
| exploring-solver/Electrinfo_tailwind | http-pass | static/Dockerfile.html.tmpl | 9.85 | 58.89 | 200 | 200 | 2.54 |
| rohan-06-eng/Learning-Web-Development | http-pass | static/Dockerfile.html.tmpl | 9.36 | 64.57 | 200 | 200 | 2.41 |
| arpan-lol/cpu-comparison | http-pass | dynamic/Dockerfile.nextjs.tmpl | 196.74 | 811.85 | 200 | 200 | 9.75 |
| exploring-solver/es_games | http-pass | static/Dockerfile.vite.tmpl | 197.08 | 175.99 | 200 | 200 | 8.79 |
| praneel1/websitedate | http-pass | static/Dockerfile.html.tmpl | 8.78 | 58.71 | 200 | 200 | 2.89 |
| hiteshchoudhary/pm2-test | startup-no-listener | dynamic/Dockerfile.node.tmpl | 20.45 | 168.20 | — | — | — |
| aryan29gupta/Development | http-pass | static/Dockerfile.html.tmpl | 8.37 | 58.71 | 200 | 200 | 4.69 |
| hiteshchoudhary/Masterji-home | http-pass | static/Dockerfile.vite.tmpl | 51.37 | 176.30 | 200 | 200 | 5.76 |
| kampaitees/Classifying-Digits-drawn-on-the-Canvas | http-pass | static/Dockerfile.html.tmpl | 8.24 | 58.72 | 200 | 200 | 2.72 |
| praneel1/neurodiv-assist | prepare-failed | static/Dockerfile.html.tmpl | 0.18 | — | — | — | — |
| hiteshchoudhary/basic-server-check | http-pass | dynamic/Dockerfile.node.tmpl | 16.93 | 164.07 | 200 | 200 | 4.12 |
| Piyush0000/logistics_Frontend | build-failed | dynamic/Dockerfile.nextjs.tmpl | 17.51 | — | — | — | — |

Median worker duration (s): 10.64 (n=50).
Median built image (MiB): 61.71 (n=44).
Median successful cross probe (ms): 4.08 (n=43).

Median successful local probe: 1.22 ms (n=43); median build/export: 10.44 s (n=44 images). Builder RX/TX: 5,700,896,871 / 18,984,695 bytes over 50 attempts, excluding source acquisition and HTTP probes. See `results.json` for per-case timing and bytes. This fixture cohort is the pre-opt-in baseline at `5647025`; it is not a production deployment result.

### Failure follow-up: observed stage, not a verified fix

| Case | Worker evidence |
|---|---|
| Influencer-Marketing-Website | Static-site preparation rejected `lib/`. The pinned directory mixes browser assets with `lib/waypoints/links.php`; it must not be published wholesale. |
| Weather-app | Static-site preparation rejected `photos/`; the pinned directory contains only image files. |
| neurodiv-assist | Static-site preparation rejected the extensionless `README`. |
| evoc_website | `npm run build` failed while Turbopack resolved Google fonts (`next/font/google queries have exactly one entry`). |
| skycast | `npm run build` failed inside Next's font loader (`Cannot read properties of null`). The two font failures don't yet have a verified common cause. |
| logistics_Frontend | Frozen pnpm install failed opening `/app/vendor/logicore-contracts-0.1.0.tgz`. The file exists in the pinned source; the worker had not copied it into the install layer. |
| pm2-test | An image was built, but `npm start` had no `start` script and the image never listened. The reference ran `node index.js`. |

All seven passed their pinned independent reference checks. That confirms an alternate runnable method; it does not count as a worker recovery. Raw build and runtime logs remain under `~/.cache/zero-devops/worker-http-loop/worker-run-2/`.
