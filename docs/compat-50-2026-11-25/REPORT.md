# Final: 50-app worker campaign

Worker: `dd5fe43bceab27eac91d6f4a6f165e4e7c99aa0d`. **50/50 measured**; 32 image archives; 14 dual HTTP passes. **Overall success: 14/50 = 28%.**

| Group | Frozen | Measured | Images | Local marker passes | Cross-container marker passes | Dual passes |
|---|---:|---:|---:|---:|---:|---:|
| new | 45 | 45 | 28 | 12 | 12 | 12 |
| retest | 5 | 5 | 4 | 2 | 2 | 2 |
| all | 50 | 50 | 32 | 14 | 14 | 14 |

Terminal stages: build-failed: 11, http-failed: 1, http-pass: 14, prepare-failed: 7, startup-no-listener: 17

## What failed after a successful build

Of 32 images, 17 never opened an HTTP port and one returned HTTP 500 to both probes (the Cloud Run shell example). Six startup logs report missing `/app/main.py`; five report `npm` missing a `start` script. Those two signals account for 11 of the 17 no-listener cases. These are startup diagnoses, not verified fixes. The NGINX demo build stopped at noninteractive base-image name resolution in Buildah, not app compilation.

The five historical failures contributed four images and two dual-probe passes: the FastAPI frontend and Fumadocs Next. Express (missing `start`) and Lithium Django (missing `main.py`) built but did not serve. Blazor Server was not detected. The new apps were not independently reference-built: failures measure default worker compatibility in this environment, not whether an app can be made to run elsewhere.

The local HTTP probe always ran first; the cross-container probe could benefit from warm startup. Do not interpret the latency difference as a network speedup.

## Measurements

| Metric | n | Median | p95 | Min | Max | Total |
|---|---:|---:|---:|---:|---:|---:|
| Worker prepare/build/export wall s (all measured) | 50 | 48.15 | 398.30 | 0.18 | 484.90 | 3806.60 |
| Build + local archive export s (images) | 32 | 53.41 | 176.19 | 19.07 | 484.64 | 2423.37 |
| Docker archive MiB (images) | 32 | 180.99 | 297.52 | 14.01 | 851.49 | 5757.52 |
| Build window RX MiB (all measured) | 50 | 71.78 | 480.70 | 0.00 | 594.01 | 6191.33 |
| Build window TX MiB (all measured) | 50 | 0.27 | 2.10 | 0.00 | 3.29 | 28.82 |
| local successful probe total ms | 14 | 86.35 | 1642.99 | 2.31 | 1642.99 | 3210.30 |
| local successful probe TTFB ms | 14 | 86.27 | 1637.31 | 2.28 | 1637.31 | 3201.59 |
| local successful probe response bytes | 14 | 2024.50 | 46649.00 | 12.00 | 46649.00 | 108062.00 |
| cross successful probe total ms | 14 | 7.69 | 22.84 | 2.60 | 22.84 | 128.81 |
| cross successful probe TTFB ms | 14 | 7.64 | 20.72 | 2.50 | 20.72 | 123.71 |
| cross successful probe response bytes | 14 | 2024.50 | 46649.00 | 12.00 | 46649.00 | 108079.00 |

## Method and limits

45 repositories not in the historical inventories plus 5 previously failing apps, one app per repository, immutable pins. No replacement after freeze. Convenience sample of services, starter apps, dashboards and browser apps, not an estimate of compatibility across GitHub. The old failures count in the 50; retest results here are fresh measurements, not copied.

The runner calls the actual worker preparation, framework selection, Buildah build/export and SSR fallback through a compiled test overlay. Tagged base images and unlocked dependencies can change. Each case starts with empty build storage. RX/TX are **outer builder eth0 counter deltas during worker preparation/build/export**, including registry pulls, dependency downloads and protocol overhead; they exclude source acquisition, HTTP probes and transfers to a production registry. An archive is a local docker-archive file, not registry-compressed size or incremental layer usage.

Runtime uses image ENTRYPOINT + CMD, no per-app overrides, no external service provisioning or production credentials. Local and separate-container GETs must end at the same target host with 2xx and a case-specific literal body marker. The runtime discovers listening ports in the isolated network namespace; no real host ports, public upload or queue. Timing is curl wall time per recorded probe, not a throughput or load benchmark. A served HTML shell is not browser interaction. Apps needing databases/configuration may not work under this default-start test. Registry/tooling failures and missing checks must not be conflated with application incompatibility.

## Frozen apps

| App | Group | Outcome | Archive MiB | Worker s | RX MiB | TX MiB | Local | Cross |
|---|---|---|---:|---:|---:|---:|---|---|
| [expressjs/express](https://github.com/expressjs/express/tree/43fca52d28a422c8be48fd489cbd4f2d6152bab6) | retest | [startup-no-listener](results/express-hello-world/result.json) | 219.7 | 50.60 | 70.984 | 0.349 | — | — |
| [tiangolo/full-stack-fastapi-template](https://github.com/tiangolo/full-stack-fastapi-template/tree/77e550a73bb49dd2967622c5ed11bf7a49603c93/frontend) | retest | [http-pass](results/fastapi-template-frontend/result.json) | 180.3 | 98.77 | 446.099 | 1.050 | 200 / pass | 200 / pass |
| [fuma-nama/fumadocs](https://github.com/fuma-nama/fumadocs/tree/d273bbf450b14f71d129f4ce0fadfec60b348555/examples/next-min) | retest | [http-pass](results/fumadocs-next-min/result.json) | 851.5 | 484.90 | 594.012 | 3.052 | 200 / pass | 200 / pass |
| [dodyg/practical-aspnetcore](https://github.com/dodyg/practical-aspnetcore/tree/d4acfb416cbd8475279899ba3677487a1d1ece0f/projects/blazor-ss/HelloWorld) | retest | [prepare-failed](results/blazor-server-helloworld/result.json) | — | 0.29 | 0.000 | 0.000 | — | — |
| [wsvincent/lithium](https://github.com/wsvincent/lithium/tree/063b54bd740750d5a46e2ede6c207eb93bd6e667) | retest | [startup-no-listener](results/lithium-django/result.json) | 219.1 | 46.41 | 77.233 | 0.290 | — | — |
| [traefik/whoami](https://github.com/traefik/whoami/tree/1ce75d01b6978863647da42557a707a479da3a51) | new | [http-pass](results/traefik-whoami/result.json) | 24.6 | 114.04 | 87.905 | 0.376 | 200 / pass | 200 / pass |
| [mccutchen/go-httpbin](https://github.com/mccutchen/go-httpbin/tree/8b1bc1433750404fefd2a419cda3720d3088701b) | new | [build-failed](results/mccutchen-go-httpbin/result.json) | — | 16.04 | 68.435 | 0.135 | — | — |
| [hashicorp/http-echo](https://github.com/hashicorp/http-echo/tree/767bbd9c3d1905acb04891d5c5e208de17b34a71) | new | [startup-no-listener](results/hashicorp-http-echo/result.json) | 14.2 | 59.49 | 71.402 | 0.119 | — | — |
| [stefanprodan/podinfo](https://github.com/stefanprodan/podinfo/tree/f72ffd4ae4a46714908911d9c56f0e5f04be8b4a) | new | [build-failed](results/stefanprodan-podinfo/result.json) | — | 58.81 | 108.833 | 0.684 | — | — |
| [docker/getting-started-app](https://github.com/docker/getting-started-app/tree/6b025fc53bc7b9bef435d6b09bcd1da5a871c9cc) | new | [startup-no-listener](results/docker-getting-started-app/result.json) | 202.6 | 29.05 | 68.009 | 0.394 | — | — |
| [docker/welcome-to-docker](https://github.com/docker/welcome-to-docker/tree/68c1b9f87c41fb3fef2667e27149865c2f42d1eb) | new | [http-pass](results/docker-welcome-to-docker/result.json) | 180.9 | 148.50 | 132.525 | 1.701 | 200 / pass | 200 / pass |
| [mendhak/docker-http-https-echo](https://github.com/mendhak/docker-http-https-echo/tree/184fd2ab87a9dfbac4d25f1260f6028df855aead) | new | [startup-no-listener](results/mendhak-docker-http-https-echo/result.json) | 182.1 | 24.14 | 63.156 | 0.265 | — | — |
| [Ealenn/Echo-Server](https://github.com/Ealenn/Echo-Server/tree/2b735482f942cbd889f1d49f3ff892364d0519ac) | new | [startup-no-listener](results/ealenn-echo-server/result.json) | 186.2 | 56.58 | 75.911 | 0.633 | — | — |
| [nginxinc/NGINX-Demos](https://github.com/nginxinc/NGINX-Demos/tree/611fa05748a4031841e5607cd3069288b0aa9973/nginx-hello) | new | [build-failed](results/nginxinc-nginx-demos/result.json) | — | 0.32 | 0.000 | 0.000 | — | — |
| [dockersamples/example-voting-app](https://github.com/dockersamples/example-voting-app/tree/63e9150ca17af4ed05880d4245e486481f73fcb4/vote) | new | [startup-no-listener](results/dockersamples-example-voting-app/result.json) | 131.4 | 22.35 | 43.503 | 0.144 | — | — |
| [paulbouwer/hello-kubernetes](https://github.com/paulbouwer/hello-kubernetes/tree/058cab182355cba0c2ec10afe61c69d9f0ddb6e8/src/app) | new | [http-pass](results/paulbouwer-hello-kubernetes/result.json) | 189.4 | 23.65 | 64.119 | 0.249 | 200 / pass | 200 / pass |
| [okteto/go-getting-started](https://github.com/okteto/go-getting-started/tree/162e009ae9cfb30f187276e7fa7ea62650c49688) | new | [http-pass](results/okteto-go-getting-started/result.json) | 16.1 | 71.66 | 72.148 | 0.181 | 200 / pass | 200 / pass |
| [heroku/node-js-getting-started](https://github.com/heroku/node-js-getting-started/tree/d33649d5edae61fc766fe6d47e530c475c05a7a0) | new | [http-pass](results/heroku-node-js-getting-started/result.json) | 172.5 | 21.84 | 61.121 | 0.159 | 200 / pass | 200 / pass |
| [heroku/python-getting-started](https://github.com/heroku/python-getting-started/tree/561bc55e4aaf22f98c040611fd613994547b31bb) | new | [startup-no-listener](results/heroku-python-getting-started/result.json) | 154.7 | 35.77 | 50.283 | 0.203 | — | — |
| [heroku/go-getting-started](https://github.com/heroku/go-getting-started/tree/ac7df2489d66d682932300505875841d71f2c50e) | new | [startup-no-listener](results/heroku-go-getting-started/result.json) | 38.5 | 176.40 | 113.394 | 0.616 | — | — |
| [heroku/java-getting-started](https://github.com/heroku/java-getting-started/tree/03e69b85ee88f39e01ccb44be71f088486912a33) | new | [http-pass](results/heroku-java-getting-started/result.json) | 228.8 | 85.13 | 480.702 | 0.861 | 200 / pass | 200 / pass |
| [spring-guides/gs-spring-boot](https://github.com/spring-guides/gs-spring-boot/tree/67f4b536d49d0fe43b67650534aed44ddffb40a3/complete) | new | [http-pass](results/spring-guides-gs-spring-boot/result.json) | 226.7 | 69.44 | 492.183 | 0.932 | 200 / pass | 200 / pass |
| [kodekloudhub/webapp-color](https://github.com/kodekloudhub/webapp-color/tree/a7771de37e382b2c2e76293c858cb5a70f9a0d43) | new | [startup-no-listener](results/kodekloudhub-webapp-color/result.json) | 122.7 | 19.23 | 42.416 | 0.122 | — | — |
| [GoogleCloudPlatform/cloud-run-samples](https://github.com/GoogleCloudPlatform/cloud-run-samples/tree/cd2eb7eb188daf9bf482e6d100777e98d6aba00c/helloworld-shell) | new | [http-failed](results/googlecloudplatform-cloud-run-samples/result.json) | 14.0 | 33.73 | 124.449 | 0.236 | 500 / fail | 500 / fail |
| [Azure-Samples/nodejs-docs-hello-world](https://github.com/Azure-Samples/nodejs-docs-hello-world/tree/ab8695145fc34326f6b31b5d55eef4f7e22e7f18) | new | [http-pass](results/azure-samples-nodejs-docs-hello-world/result.json) | 189.8 | 29.38 | 64.484 | 0.249 | 200 / pass | 200 / pass |
| [Azure-Samples/python-docs-hello-world](https://github.com/Azure-Samples/python-docs-hello-world/tree/88e10137a9c852d02b3ca4b0a5cac46c419b55d9) | new | [startup-no-listener](results/azure-samples-python-docs-hello-world/result.json) | 122.7 | 20.65 | 42.456 | 0.138 | — | — |
| [filebrowser/filebrowser](https://github.com/filebrowser/filebrowser/tree/833d908884d5c801f30f5c098d7977177eb3a36b) | new | [build-failed](results/filebrowser-filebrowser/result.json) | — | 67.09 | 206.437 | 1.542 | — | — |
| [owncast/owncast](https://github.com/owncast/owncast/tree/b8e5c4b019f7fb7d264df0c140a4ea439e93ef50) | new | [build-failed](results/owncast-owncast/result.json) | — | 398.30 | 150.551 | 1.064 | — | — |
| [CorentinTh/it-tools](https://github.com/CorentinTh/it-tools/tree/d505845f918e946ec300af7b36efc107e2f66e9e) | new | [prepare-failed](results/corentinth-it-tools/result.json) | — | 0.24 | 0.000 | 0.000 | — | — |
| [benbusby/whoogle-search](https://github.com/benbusby/whoogle-search/tree/0543f86528678ab60a20b3049483975add6b6e40) | new | [startup-no-listener](results/benbusby-whoogle-search/result.json) | 174.7 | 49.90 | 57.373 | 0.262 | — | — |
| [PrivateBin/PrivateBin](https://github.com/PrivateBin/PrivateBin/tree/cebea8468e833f651021154cb6be6afee47f23e9) | new | [http-pass](results/privatebin-privatebin/result.json) | 112.7 | 26.00 | 113.251 | 0.333 | 200 / pass | 200 / pass |
| [sissbruecker/linkding](https://github.com/sissbruecker/linkding/tree/27b7303baf41bb28babc610ac8eaa486e1ddfab5) | new | [build-failed](results/sissbruecker-linkding/result.json) | — | 7.49 | 41.532 | 0.098 | — | — |
| [bastienwirtz/homer](https://github.com/bastienwirtz/homer/tree/b3f7fd87813ce4ea9c4ab91f9ffdca81c7e19db2) | new | [http-pass](results/bastienwirtz-homer/result.json) | 181.0 | 77.77 | 135.733 | 0.971 | 200 / pass | 200 / pass |
| [pawelmalak/flame](https://github.com/pawelmalak/flame/tree/3e03c25138df4321143c4fbd1a99468ff375ebb2) | new | [startup-no-listener](results/pawelmalak-flame/result.json) | 266.7 | 61.41 | 76.273 | 0.494 | — | — |
| [lissy93/dashy](https://github.com/lissy93/dashy/tree/ea81d6cbdcb56b81fc20e2b466f6af6a8ad42293) | new | [http-pass](results/lissy93-dashy/result.json) | 189.8 | 143.13 | 319.142 | 0.889 | 200 / pass | 200 / pass |
| [usememos/memos](https://github.com/usememos/memos/tree/1656ef0d66afbf33af87c1fe0470d3960beaf46a) | new | [build-failed](results/usememos-memos/result.json) | — | 119.55 | 284.633 | 2.097 | — | — |
| [hedgedoc/hedgedoc](https://github.com/hedgedoc/hedgedoc/tree/c937fd26b5d20ca8b2c5fd26e5b467f0a5c03e08/frontend) | new | [prepare-failed](results/hedgedoc-hedgedoc/result.json) | — | 0.26 | 0.000 | 0.000 | — | — |
| [glanceapp/glance](https://github.com/glanceapp/glance/tree/53aec7f392ca72143870dcb45526ec7c80a68f32) | new | [startup-no-listener](results/glanceapp-glance/result.json) | 29.1 | 131.04 | 132.770 | 0.729 | — | — |
| [gabrielecirulli/2048](https://github.com/gabrielecirulli/2048/tree/478b6ec346e3787f589e4af751378d06ded4cbbc) | new | [prepare-failed](results/gabrielecirulli-2048/result.json) | — | 0.20 | 0.000 | 0.000 | — | — |
| [Hextris/hextris](https://github.com/Hextris/hextris/tree/3f4847dc8fd7dab3d1c87e6324b9159d92fbd396) | new | [prepare-failed](results/hextris-hextris/result.json) | — | 0.19 | 0.000 | 0.000 | — | — |
| [ellisonleao/clumsy-bird](https://github.com/ellisonleao/clumsy-bird/tree/fae3d487d5102af29fb3f78431cbd45e9b83aed3) | new | [startup-no-listener](results/ellisonleao-clumsy-bird/result.json) | 297.5 | 92.08 | 80.073 | 0.282 | — | — |
| [mozilla/BrowserQuest](https://github.com/mozilla/BrowserQuest/tree/af32d247cac3495ca430d0effbb88dd5f3250b2c) | new | [build-failed](results/mozilla-browserquest/result.json) | — | 17.86 | 60.775 | 0.159 | — | — |
| [chvin/react-tetris](https://github.com/chvin/react-tetris/tree/89435b72f127b67f95870c515a130cbff38fd7cf) | new | [build-failed](results/chvin-react-tetris/result.json) | — | 440.63 | 180.730 | 3.288 | — | — |
| [jakesgordon/javascript-tetris](https://github.com/jakesgordon/javascript-tetris/tree/e5c0c42f7dac0f3514a55eff656c6e22e95d68ed) | new | [prepare-failed](results/jakesgordon-javascript-tetris/result.json) | — | 0.21 | 0.000 | 0.000 | — | — |
| [1j01/jspaint](https://github.com/1j01/jspaint/tree/53be67ab8c47cc0d2168899e7481bc04839c4c81) | new | [startup-no-listener](results/1j01-jspaint/result.json) | 241.7 | 33.12 | 64.108 | 0.169 | — | — |
| [hoppscotch/hoppscotch](https://github.com/hoppscotch/hoppscotch/tree/6177eae1875ea4cc8fc46604d65bf85478912d85/packages/hoppscotch-selfhost-web) | new | [build-failed](results/hoppscotch-hoppscotch/result.json) | — | 191.17 | 380.909 | 1.806 | — | — |
| [shlinkio/shlink-web-client](https://github.com/shlinkio/shlink-web-client/tree/249050fb4d4976917adf6fab94c5b02f70beec86) | new | [http-pass](results/shlinkio-shlink-web-client/result.json) | 181.0 | 74.60 | 147.552 | 0.852 | 200 / pass | 200 / pass |
| [jgraph/drawio](https://github.com/jgraph/drawio/tree/f411a11f4f6b8994d869bdbc45f4d4d9e2284f34/src/main/webapp) | new | [prepare-failed](results/jgraph-drawio/result.json) | — | 0.18 | 0.000 | 0.000 | — | — |
| [librespeed/speedtest](https://github.com/librespeed/speedtest/tree/a19536661e937535c4adbd74fe00af5aad34c152) | new | [startup-no-listener](results/librespeed-speedtest/result.json) | 214.9 | 19.39 | 60.249 | 0.114 | — | — |
| [plausible/analytics](https://github.com/plausible/analytics/tree/e0fcbed7fa8d53468eadb41d6a2558d139fb6d75) | new | [build-failed](results/plausible-analytics/result.json) | — | 57.63 | 183.479 | 0.535 | — | — |
