# Changelog

## [1.2.1](https://github.com/opsllama/opsllama/compare/v1.2.0...v1.2.1) (2026-12-29)


### Documentation

* fix vLLM and llama.cpp examples, per-backend flag behaviour and security scope ([#595](https://github.com/opsllama/opsllama/issues/595)) ([49788dc](https://github.com/opsllama/opsllama/commit/49788dc807012ad2f2c0605e67509ed61f3283d3))


### Build System

* **deps:** bump codecov/codecov-action from 7.1.1 to 7.2.0 in the actions group ([#590](https://github.com/opsllama/opsllama/issues/590)) ([89a4165](https://github.com/opsllama/opsllama/commit/89a4165c5ada519a09708575ec4f01089c45cdd0))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/cloudwatch from 1.77.1 to 1.79.3 ([#593](https://github.com/opsllama/opsllama/issues/593)) ([568a0f3](https://github.com/opsllama/opsllama/commit/568a0f3646403c561ad54c1f03fb51ad0b4a383a))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/ecs from 1.106.3 to 1.109.2 ([#592](https://github.com/opsllama/opsllama/issues/592)) ([93a6340](https://github.com/opsllama/opsllama/commit/93a634024f8eda997fde7a3a7b59ff2143b4e84c))

## [1.2.0](https://github.com/opsllama/opsllama/compare/v1.1.0...v1.2.0) (2026-12-29)


### Features

* **llm:** add zero-SDK openaicompat client with vllm and llamacpp profiles ([#113](https://github.com/opsllama/opsllama/issues/113), [#129](https://github.com/opsllama/opsllama/issues/129)) ([#585](https://github.com/opsllama/opsllama/issues/585)) ([09c9ef3](https://github.com/opsllama/opsllama/commit/09c9ef3d43a5e9f60457dc030c8a9887b477b1f2))
* **llm:** introduce runtime-neutral internal/llm abstraction and tool_call_id pairing ([#582](https://github.com/opsllama/opsllama/issues/582)) ([#583](https://github.com/opsllama/opsllama/issues/583)) ([154e687](https://github.com/opsllama/opsllama/commit/154e687ee344a15b6538326755972dc13eea8f07))


### Bug Fixes

* **modelbench:** score Ollama XML tool-call errors as model failures and add 2026-12-23 benchmarks ([#588](https://github.com/opsllama/opsllama/issues/588)) ([#589](https://github.com/opsllama/opsllama/issues/589)) ([bb4c4b2](https://github.com/opsllama/opsllama/commit/bb4c4b2728b136ed5a852560c9a505cffd7e78ee))
* **release:** delegate release-override to release-please via Release-As ([#570](https://github.com/opsllama/opsllama/issues/570)) ([#587](https://github.com/opsllama/opsllama/issues/587)) ([640cfe5](https://github.com/opsllama/opsllama/commit/640cfe579ccf27deb459eb58be6e82689718935a))
* **release:** gate multi-arch container image with Trivy before GHCR push ([#569](https://github.com/opsllama/opsllama/issues/569)) ([#586](https://github.com/opsllama/opsllama/issues/586)) ([03368c3](https://github.com/opsllama/opsllama/commit/03368c319707ec13aaffb756b3aa350663f4f9bd))

## [1.1.0](https://github.com/opsllama/opsllama/compare/v1.0.3...v1.1.0) (2026-12-22)


### Features

* **bench:** add reproducible model benchmark with report-accuracy scoring ([#523](https://github.com/opsllama/opsllama/issues/523)) ([#532](https://github.com/opsllama/opsllama/issues/532)) ([ea6270a](https://github.com/opsllama/opsllama/commit/ea6270ad53d4431cfd18ab414f04e4bd854fde89))
* **cli:** add opsllama doctor pre-flight checks ([#517](https://github.com/opsllama/opsllama/issues/517)) ([#581](https://github.com/opsllama/opsllama/issues/581)) ([b30a483](https://github.com/opsllama/opsllama/commit/b30a483c708204deba29de65654f4b9b61f42ab0))
* **clients:** authenticate GKE kubeconfigs in-process via ADC ([#549](https://github.com/opsllama/opsllama/issues/549)) ([01665e7](https://github.com/opsllama/opsllama/commit/01665e7af8101605248361dc1c4f3539ae7863e5))
* **clients:** recognise EKS kubeconfig exec plugins in-process ([#576](https://github.com/opsllama/opsllama/issues/576)) ([e4b849e](https://github.com/opsllama/opsllama/commit/e4b849e979675689d781a23edbec1e30b51ff407))
* **demo:** add reproducible demo script, sample report, and terminal recording ([#522](https://github.com/opsllama/opsllama/issues/522)) ([#528](https://github.com/opsllama/opsllama/issues/528)) ([a79764a](https://github.com/opsllama/opsllama/commit/a79764a6e8b7734512910a6db5ca0c3649d41c5e))
* **modelbench:** store full trials, span-scope negation, and check evidence facts ([#533](https://github.com/opsllama/opsllama/issues/533)) ([#578](https://github.com/opsllama/opsllama/issues/578)) ([4d348ac](https://github.com/opsllama/opsllama/commit/4d348ac8ce3f06fef054885732da3254be4a5627))
* **ollama:** add Close() to release HTTP connection pool ([#563](https://github.com/opsllama/opsllama/issues/563)) ([a8e3fb9](https://github.com/opsllama/opsllama/commit/a8e3fb9c289afd58853043b770977f0bafd272a6))


### Bug Fixes

* **agent:** deduplicate repeated final report evidence ([#525](https://github.com/opsllama/opsllama/issues/525)) ([a158122](https://github.com/opsllama/opsllama/commit/a15812218009def80eae2ade3c04250f105d550f))
* **clients:** keep AWS CA bundle when --proxy is set ([#537](https://github.com/opsllama/opsllama/issues/537)) ([37dafbd](https://github.com/opsllama/opsllama/commit/37dafbda8e7b9ddcaee84ef9a9fd36756125dd63))
* **clients:** validate only selected kubeconfig context ([#548](https://github.com/opsllama/opsllama/issues/548)) ([38a6b53](https://github.com/opsllama/opsllama/commit/38a6b53a16b8ebbe50873810aa17a66332d36667))
* **cli:** separate progress to stderr and normalize non-TTY report output ([#515](https://github.com/opsllama/opsllama/issues/515)) ([#579](https://github.com/opsllama/opsllama/issues/579)) ([4c130f3](https://github.com/opsllama/opsllama/commit/4c130f3c9263563915da8e0e1617ef61c34ca0b2))
* **deps:** bump ollama/helm/mcp patches and fix streaming test mocks ([#554](https://github.com/opsllama/opsllama/issues/554)) ([d2714b3](https://github.com/opsllama/opsllama/commit/d2714b3c61556bea06190c3e838daa7d21c86ed8))
* **k8s:** paginate and set Truncated in TopNodes, TopPods, and ListWarningEvents ([#572](https://github.com/opsllama/opsllama/issues/572)) ([581d740](https://github.com/opsllama/opsllama/commit/581d740f9c8ccaa9ffd49bdf03f4dff7f80f516f))
* **modelbench:** harden grounding corpus, Helm gate, and text-parsing checks ([#574](https://github.com/opsllama/opsllama/issues/574)) ([9db4e29](https://github.com/opsllama/opsllama/commit/9db4e2996169c7636e0f5327cc1d31753a7304cb))
* **ollama:** invalidate toolCache when registry tool count changes ([#573](https://github.com/opsllama/opsllama/issues/573)) ([bf355b3](https://github.com/opsllama/opsllama/commit/bf355b30d48e7b1487d48d372dcd34a082ef9cc0))
* **preflight:** explain how to enable AWS tools when unconfigured ([#580](https://github.com/opsllama/opsllama/issues/580)) ([7c44ce5](https://github.com/opsllama/opsllama/commit/7c44ce52edb6c134dfd88c39303d4f95107539ce))
* **security:** patch Go/x/net CVEs, allow Go PATENTS license, and gate PRs with Trivy ([#552](https://github.com/opsllama/opsllama/issues/552)) ([f823cce](https://github.com/opsllama/opsllama/commit/f823cce5b48b17db641b7d2f55104a61547b689c))


### Documentation

* **airgap:** add a cold-start check to the validation checklist ([#539](https://github.com/opsllama/opsllama/issues/539)) ([1e87235](https://github.com/opsllama/opsllama/commit/1e872359cd510ac495c6063a49fdf66157d54357))
* **airgap:** correct where models are stored and how to restore them ([#538](https://github.com/opsllama/opsllama/issues/538)) ([e4fbc6c](https://github.com/opsllama/opsllama/commit/e4fbc6c5ebaf201ec7eb7a9f71022a87e79ffb84))
* **deploying:** give the full command to trigger the CronJob by hand ([#535](https://github.com/opsllama/opsllama/issues/535)) ([8659c25](https://github.com/opsllama/opsllama/commit/8659c252b4341886b9978cd9be6893d9997069e9))
* shorten the README and move reference detail into docs/ ([#534](https://github.com/opsllama/opsllama/issues/534)) ([198d4f0](https://github.com/opsllama/opsllama/commit/198d4f0e0ba94e1198db684cfd9185ed1ff17703))


### Build System

* **deps:** bump github.com/aws/aws-sdk-go-v2/service/ec2 from 1.352.0 to 1.354.0 ([#545](https://github.com/opsllama/opsllama/issues/545)) ([161ed2a](https://github.com/opsllama/opsllama/commit/161ed2acea77c3d6dd2f4960fe2109e8a28da090))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/ec2 from 1.354.0 to 1.356.1 ([#557](https://github.com/opsllama/opsllama/issues/557)) ([606c609](https://github.com/opsllama/opsllama/commit/606c6090d5c2eb87625ddc49e10cc1fe7475fb05))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/pi from 1.46.12 to 1.47.1 ([#547](https://github.com/opsllama/opsllama/issues/547)) ([343cd4c](https://github.com/opsllama/opsllama/commit/343cd4c318953977f0aa1cf5a2ee679535c07c47))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/pi from 1.47.1 to 1.48.2 ([#556](https://github.com/opsllama/opsllama/issues/556)) ([67900be](https://github.com/opsllama/opsllama/commit/67900beaa232779a1f6578350751765296ff43ca))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/rds from 1.136.0 to 1.139.1 ([#559](https://github.com/opsllama/opsllama/issues/559)) ([7f11aef](https://github.com/opsllama/opsllama/commit/7f11aeff381aa544b86622d7f03ef77ddc2a6da6))
* **deps:** bump google.golang.org/grpc from 1.85.0 to 1.86.0 ([#558](https://github.com/opsllama/opsllama/issues/558)) ([58aff14](https://github.com/opsllama/opsllama/commit/58aff14f3796015222c1541561f6add236949aa3))
* **deps:** bump the actions group with 2 updates ([#542](https://github.com/opsllama/opsllama/issues/542)) ([8a3f3ec](https://github.com/opsllama/opsllama/commit/8a3f3ecf1668dc6dfa67df45a926307e5ddf041f))
* **deps:** bump the actions group with 4 updates ([#555](https://github.com/opsllama/opsllama/issues/555)) ([bba8f87](https://github.com/opsllama/opsllama/commit/bba8f875c3ea0825e1aa72a86ba51fdf0228b6ef))

## [1.0.3](https://github.com/opsllama/opsllama/compare/v1.0.2...v1.0.3) (2026-12-09)


### Bug Fixes

* **agent:** separate observed findings from hypotheses and require evidence ([#513](https://github.com/opsllama/opsllama/issues/513)) ([#524](https://github.com/opsllama/opsllama/issues/524)) ([26bd47a](https://github.com/opsllama/opsllama/commit/26bd47af0a7179adee503ccb727cfa8a40bec273))
* **audit:** record every tool call in the audit trail ([#511](https://github.com/opsllama/opsllama/issues/511)) ([607466c](https://github.com/opsllama/opsllama/commit/607466c9a5882dfbc0b64b63e1a6d881d0a82a4c))
* **eks:** send X-Amz-Expires in EKS tokens and tell 401 from 403 ([#510](https://github.com/opsllama/opsllama/issues/510)) ([1cb54db](https://github.com/opsllama/opsllama/commit/1cb54db0ef67490796ec58cc620b5cfda4e7f462))
* report timestamps in UTC and return partial cluster overviews ([#512](https://github.com/opsllama/opsllama/issues/512)) ([08f8ee6](https://github.com/opsllama/opsllama/commit/08f8ee6c6c2b48a01ded88abbb9d047dae8cba23))
* **scripts:** add explicit return to nproc shim ([#520](https://github.com/opsllama/opsllama/issues/520)) ([d2b046c](https://github.com/opsllama/opsllama/commit/d2b046c18560395efbfbb279f92a6804ec76569f))


### Documentation

* clarify README quick start, Helm chart contents and report caveats ([#521](https://github.com/opsllama/opsllama/issues/521)) ([a58eb28](https://github.com/opsllama/opsllama/commit/a58eb28fa721fcdbbbe4d51388b632bd4c5f48e8))

## [1.0.2](https://github.com/opsllama/opsllama/compare/v1.0.1...v1.0.2) (2026-12-08)


### Documentation

* clarify the project description in the CLI and packages ([#507](https://github.com/opsllama/opsllama/issues/507)) ([d098ec5](https://github.com/opsllama/opsllama/commit/d098ec55c19dece3de7c0f58b1b47bacbabc12eb))


### Build System

* sign and notarize macOS binaries with Apple ([#509](https://github.com/opsllama/opsllama/issues/509)) ([b0bffb7](https://github.com/opsllama/opsllama/commit/b0bffb7c1811296351c264adae1f264cb25f5dfa))

## [1.0.1](https://github.com/opsllama/opsllama/compare/v1.0.0...v1.0.1) (2026-12-08)


### Bug Fixes

* **release:** attach release assets before publishing the release ([#505](https://github.com/opsllama/opsllama/issues/505)) ([b80534d](https://github.com/opsllama/opsllama/commit/b80534da6cdb74227366b1ec6108f055fb2e2ec1))

## [1.0.0](https://github.com/opsllama/opsllama/compare/v0.1.0...v1.0.0) (2026-12-08)


### Features

* add --log-level, --log-file, and --log-tool-bodies flags (issue [#8](https://github.com/opsllama/opsllama/issues/8)) ([#56](https://github.com/opsllama/opsllama/issues/56)) ([1591026](https://github.com/opsllama/opsllama/commit/1591026c67981e8e4ab9fec37a02fdc545d056e3))
* add --otel-insecure flag to make OTLP TLS configurable ([#55](https://github.com/opsllama/opsllama/issues/55)) ([c5f01ad](https://github.com/opsllama/opsllama/commit/c5f01add72fa1373fd1fad1944be86e656695600)), closes [#3](https://github.com/opsllama/opsllama/issues/3)
* add k8s_list_nodes, k8s_describe_node, k8s_get_node_events tools ([#22](https://github.com/opsllama/opsllama/issues/22)) ([#104](https://github.com/opsllama/opsllama/issues/104)) ([61e8a97](https://github.com/opsllama/opsllama/commit/61e8a9768212412699abfbaf5671bf2c696b929a))
* **agent:** add defer/recover panic guard to executeTool ([#51](https://github.com/opsllama/opsllama/issues/51)) ([a0f633e](https://github.com/opsllama/opsllama/commit/a0f633e41e02080e1c841549914e95519c6b19d6)), closes [#44](https://github.com/opsllama/opsllama/issues/44)
* **agent:** implement Ollama model pre-warming capability during startup ([#287](https://github.com/opsllama/opsllama/issues/287)) ([#425](https://github.com/opsllama/opsllama/issues/425)) ([fe59c89](https://github.com/opsllama/opsllama/commit/fe59c8944377e9ad9ec791112dfbe548a309b819))
* **async:** implement operation_id and next_poll_after (closes [#18](https://github.com/opsllama/opsllama/issues/18)) ([#152](https://github.com/opsllama/opsllama/issues/152)) ([223c4df](https://github.com/opsllama/opsllama/commit/223c4df40ae72264969abf15751e903ae06f1b0a))
* **audit:** add correlation fields to audit events for tracing ([#84](https://github.com/opsllama/opsllama/issues/84)) ([2df9216](https://github.com/opsllama/opsllama/commit/2df92164b8e4ed1eec55fa660897d78a65f452a5))
* **aws:** CloudWatch foundation tools (get_metric, describe_alarms, logs_query) ([#236](https://github.com/opsllama/opsllama/issues/236)) ([4b5cf80](https://github.com/opsllama/opsllama/commit/4b5cf8082d9d4e693183a2c657bea35dad50f724)), closes [#191](https://github.com/opsllama/opsllama/issues/191)
* **aws:** DynamoDB diagnostics and CloudWatch refactoring ([#198](https://github.com/opsllama/opsllama/issues/198)) ([#238](https://github.com/opsllama/opsllama/issues/238)) ([ec17815](https://github.com/opsllama/opsllama/commit/ec17815cd8c2f5be84b82eab3306e641e49b06f1))
* **aws:** EC2 instance diagnostics tools ([#207](https://github.com/opsllama/opsllama/issues/207)) ([#245](https://github.com/opsllama/opsllama/issues/245)) ([ce30278](https://github.com/opsllama/opsllama/commit/ce30278055a80a842347237becf1c0f70ca558ba))
* **aws:** ElastiCache diagnostics tools ([#196](https://github.com/opsllama/opsllama/issues/196)) ([#243](https://github.com/opsllama/opsllama/issues/243)) ([a49ca01](https://github.com/opsllama/opsllama/commit/a49ca018e6b84dc0c6d97a3247b0c8378cf52fde))
* **aws:** implement Lambda diagnostics tools ([#199](https://github.com/opsllama/opsllama/issues/199)) ([#267](https://github.com/opsllama/opsllama/issues/267)) ([f24f056](https://github.com/opsllama/opsllama/commit/f24f056e7ce565cc78c1e246a4feda2854d6f629))
* **aws:** MSK diagnostics tools (cluster status, consumer lag, broker metrics) ([#203](https://github.com/opsllama/opsllama/issues/203)) ([#265](https://github.com/opsllama/opsllama/issues/265)) ([27a9f46](https://github.com/opsllama/opsllama/commit/27a9f46b39e4abf3b4e677e83dae5587b2a90c2b))
* **aws:** OpenSearch Service diagnostics tools ([#204](https://github.com/opsllama/opsllama/issues/204)) ([#266](https://github.com/opsllama/opsllama/issues/266)) ([a82e3eb](https://github.com/opsllama/opsllama/commit/a82e3eb9ad602d55675a9016525144bd595ed873))
* **aws:** RDS core diagnostics tools ([#192](https://github.com/opsllama/opsllama/issues/192)) ([#241](https://github.com/opsllama/opsllama/issues/241)) ([f09f5be](https://github.com/opsllama/opsllama/commit/f09f5befdf834e5867752cc981b8cc475bb491a5))
* **aws:** RDS Performance Insights tools ([#193](https://github.com/opsllama/opsllama/issues/193)) ([#244](https://github.com/opsllama/opsllama/issues/244)) ([45bb4d0](https://github.com/opsllama/opsllama/commit/45bb4d0027cc9e43d6ac1a186bc8559d8f90f840))
* **aws:** SQS diagnostics tools (queue depth, age, throughput, DLQ) ([#197](https://github.com/opsllama/opsllama/issues/197)) ([#242](https://github.com/opsllama/opsllama/issues/242)) ([38a87e1](https://github.com/opsllama/opsllama/commit/38a87e1bc6ac870e4ebea9882c9c8dd613230192))
* **budget:** default max iterations and tool calls to unlimited ([2e583e7](https://github.com/opsllama/opsllama/commit/2e583e7a7864caa835b177e295a941146f6011a7))
* cap logged tool summary length to prevent log bloat ([#179](https://github.com/opsllama/opsllama/issues/179)) ([1a3fe55](https://github.com/opsllama/opsllama/commit/1a3fe55191fa66c142ab0d54f8f269633a847acd))
* **cli:** wire --enable-mcp and --mcp-config flags and document MCP setup ([dac7b70](https://github.com/opsllama/opsllama/commit/dac7b70b2574b9ce6adb38edfcea7d09d2064bb2))
* **config:** add --proxy flag for outbound HTTP and OTLP connections ([#367](https://github.com/opsllama/opsllama/issues/367)) ([0cc72e9](https://github.com/opsllama/opsllama/commit/0cc72e9f4e16aadcf4630ad5a270242208c490ab))
* **config:** add JSON config file and config init/show/path commands (closes [#116](https://github.com/opsllama/opsllama/issues/116)) ([#155](https://github.com/opsllama/opsllama/issues/155)) ([bd87633](https://github.com/opsllama/opsllama/commit/bd876333afd22de23dfe3364dc1a7e54699f3b2a))
* **config:** clamp and warn when max-context-tokens exceeds num-ctx ([#157](https://github.com/opsllama/opsllama/issues/157)) ([#178](https://github.com/opsllama/opsllama/issues/178)) ([30122d4](https://github.com/opsllama/opsllama/commit/30122d4e9ba505c1d992d5e007c8e23124139196))
* **config:** validate --otel-protocol and reject unrecognized values ([#177](https://github.com/opsllama/opsllama/issues/177)) ([bf16f53](https://github.com/opsllama/opsllama/commit/bf16f537af4ef0a5b4b2f2e34d05e9e5fe1fbe33)), closes [#94](https://github.com/opsllama/opsllama/issues/94)
* context token usage tracking and dynamic summarization ([#128](https://github.com/opsllama/opsllama/issues/128)) ([#150](https://github.com/opsllama/opsllama/issues/150)) ([2d66113](https://github.com/opsllama/opsllama/commit/2d661134aa8a5c5bba8db3ae51956417c5151f39))
* **elbv2:** implement ELBv2 diagnostics ([#202](https://github.com/opsllama/opsllama/issues/202)) ([#239](https://github.com/opsllama/opsllama/issues/239)) ([f73d9cd](https://github.com/opsllama/opsllama/commit/f73d9cd10daf9a132ef83e6bf2ee2ad231022f5d))
* emit opsllama.* OTel metric set (closes [#4](https://github.com/opsllama/opsllama/issues/4)) ([#134](https://github.com/opsllama/opsllama/issues/134)) ([5034eb5](https://github.com/opsllama/opsllama/commit/5034eb5db013ea62c4ebdbcaba2ad737cda0dc72))
* **gitops:** Argo CD and Flux tools for GitOps sync status (issue [#15](https://github.com/opsllama/opsllama/issues/15)) ([#101](https://github.com/opsllama/opsllama/issues/101)) ([a9a1344](https://github.com/opsllama/opsllama/commit/a9a1344e64448e2c626556266173fa5c20bcfac8))
* **helm:** add helm_rollback tool gated behind --enable-helm-rollback ([#138](https://github.com/opsllama/opsllama/issues/138)) ([5f50cee](https://github.com/opsllama/opsllama/commit/5f50cee098ac55f9a3ad7ddbe7dbe782e9e4e6db)), closes [#21](https://github.com/opsllama/opsllama/issues/21)
* **helm:** add read-only Helm inspection tools (closes [#20](https://github.com/opsllama/opsllama/issues/20)) ([#142](https://github.com/opsllama/opsllama/issues/142)) ([e23cb90](https://github.com/opsllama/opsllama/commit/e23cb90b049b4c1997b4ca0bd819317895d4df9c))
* **helm:** implement delete-stale-resources step in helm_rollback ([#190](https://github.com/opsllama/opsllama/issues/190)) ([#222](https://github.com/opsllama/opsllama/issues/222)) ([cd634d2](https://github.com/opsllama/opsllama/commit/cd634d276c198f5132a89141b06dd87e925b829c))
* **helm:** opsllama chart with RBAC + IRSA/Pod Identity service account ([#221](https://github.com/opsllama/opsllama/issues/221)) ([51ef2cd](https://github.com/opsllama/opsllama/commit/51ef2cd2c237573ecb4a23359bfbf425acee4846))
* implement SRE ECS diagnostics tools and fix cloudwatch tools cognitive complexity ([#208](https://github.com/opsllama/opsllama/issues/208)) ([#240](https://github.com/opsllama/opsllama/issues/240)) ([c2ce63c](https://github.com/opsllama/opsllama/commit/c2ce63c4faed8bc4f802e7ead1a111a004f989f8))
* **inference:** expose model inference parameters as CLI flags (closes [#133](https://github.com/opsllama/opsllama/issues/133)) ([#149](https://github.com/opsllama/opsllama/issues/149)) ([022e2f0](https://github.com/opsllama/opsllama/commit/022e2f02a50151cad1aee7525a02280529f4a5f5))
* **instructions:** load OLLAMA.md and other agent instruction files ([#154](https://github.com/opsllama/opsllama/issues/154)) ([ddab77f](https://github.com/opsllama/opsllama/commit/ddab77fa31f5e83856615e815dd078378e5b98e4))
* **k8s:** add GPU overview tool, node labels, pod scheduling fields, and GPU skill ([168f19c](https://github.com/opsllama/opsllama/commit/168f19c848bb5b445c8f61090ea5180f638fdc20))
* **k8s:** add k8s_list_failing_workloads and top-down investigation prompt ([#139](https://github.com/opsllama/opsllama/issues/139)) ([cbee6a7](https://github.com/opsllama/opsllama/commit/cbee6a78c0116e97d8f5ab68d137a4e885702d80)), closes [#25](https://github.com/opsllama/opsllama/issues/25)
* **k8s:** add k8s_rollout_undo tool gated behind --enable-rollout-undo ([#107](https://github.com/opsllama/opsllama/issues/107)) ([8d201e5](https://github.com/opsllama/opsllama/commit/8d201e5307f2b95883e8a3eb1cbd4fef36c5f618)), closes [#13](https://github.com/opsllama/opsllama/issues/13)
* **k8s:** add pagination support to Kubernetes pod listing tools ([#85](https://github.com/opsllama/opsllama/issues/85)) ([9f572c4](https://github.com/opsllama/opsllama/commit/9f572c49adc46daa8cc27783aa9dce14e9585a4d)), closes [#46](https://github.com/opsllama/opsllama/issues/46)
* **k8s:** add resource constraint tools for issue [#24](https://github.com/opsllama/opsllama/issues/24) ([#109](https://github.com/opsllama/opsllama/issues/109)) ([1c1aa93](https://github.com/opsllama/opsllama/commit/1c1aa934358ccefbd1b64e3508578a48570549d6))
* **k8s:** expose workload conditions in k8s_get_workload_status (issue [#23](https://github.com/opsllama/opsllama/issues/23)) ([#106](https://github.com/opsllama/opsllama/issues/106)) ([895d459](https://github.com/opsllama/opsllama/commit/895d459e65d20d5479e675e937768987a4dcfa4c))
* **k8s:** implement intent-aware system prompt and k8s_cluster_overview tool ([#140](https://github.com/opsllama/opsllama/issues/140)) ([2b31666](https://github.com/opsllama/opsllama/commit/2b31666ffec55296776499f9769942becb3086ce))
* **k8s:** include container spec details in k8s_get_pod output ([3203297](https://github.com/opsllama/opsllama/commit/3203297663941febde3025feba5031a0676c1769))
* **k8s:** include matching pod names in k8s_get_workload_status ([6e0c976](https://github.com/opsllama/opsllama/commit/6e0c976eb0e48aa91f6133a03dc3f7d36f9bc90f))
* **k8s:** include probe and securityContext summaries in k8s_get_pod ([884f1a8](https://github.com/opsllama/opsllama/commit/884f1a8f532f53eab26cb4150aa4f854cdafd813))
* **karpenter:** add NodePool and NodeClaim diagnostic tools (closes [#27](https://github.com/opsllama/opsllama/issues/27)) ([#136](https://github.com/opsllama/opsllama/issues/136)) ([494d1f2](https://github.com/opsllama/opsllama/commit/494d1f22df3e56af1155bb8ac74bfe2982ab1b12))
* **keda:** add KEDA ScaledObject and ScaledJob diagnostic tools (closes [#26](https://github.com/opsllama/opsllama/issues/26)) ([#135](https://github.com/opsllama/opsllama/issues/135)) ([399e813](https://github.com/opsllama/opsllama/commit/399e813250b0dab08b2bd4b5718d7148ad06529d))
* **mcp:** add Streamable HTTP and stdio MCP client and tool adapter ([7d157c1](https://github.com/opsllama/opsllama/commit/7d157c1213a50eecb115959b57be2eac579b1e0d))
* **multi-cluster:** add comma-separated --cluster support and per-tool cluster routing ([#153](https://github.com/opsllama/opsllama/issues/153)) ([53145c6](https://github.com/opsllama/opsllama/commit/53145c65012554509e303e2f2785e7fc1755a509))
* **observability:** add read-only Datadog and NewRelic tools ([#151](https://github.com/opsllama/opsllama/issues/151)) ([61e19d0](https://github.com/opsllama/opsllama/commit/61e19d02d16e661cd6775858e55d037241b4aff8))
* **opsllama:** initial implementation for Kubernetes/EKS diagnostics ([#2](https://github.com/opsllama/opsllama/issues/2)) ([0a11cb9](https://github.com/opsllama/opsllama/commit/0a11cb9ebce84d375515b4df44f0d6a96590dbd7))
* **otel:** wire otelaws and otelhttp middleware on AWS/K8s clients ([#99](https://github.com/opsllama/opsllama/issues/99)) ([ec0282c](https://github.com/opsllama/opsllama/commit/ec0282c37a07c1b4f83dce61a53fd97a8a3c16b8))
* **prometheus:** add 7 Prometheus tools with discovery-first workflow (closes [#14](https://github.com/opsllama/opsllama/issues/14)) ([#141](https://github.com/opsllama/opsllama/issues/141)) ([012b1e7](https://github.com/opsllama/opsllama/commit/012b1e77adb08d9289edbdbd58806170f486f2fb))
* **release:** GoReleaser cross-platform binaries + Homebrew tap ([#215](https://github.com/opsllama/opsllama/issues/215)) ([93482b4](https://github.com/opsllama/opsllama/commit/93482b4db056462aca661d006e0278ac4ff78eba))
* **release:** release-please pipeline, manual override, and Helm chart OCI publish ([#216](https://github.com/opsllama/opsllama/issues/216)) ([ca2a4a7](https://github.com/opsllama/opsllama/commit/ca2a4a76ea111b9ee6eb108d0ac0c8ce0b1e46a0))
* **security:** redact credentials from process listings using --secrets-file ([#326](https://github.com/opsllama/opsllama/issues/326)) ([73cb965](https://github.com/opsllama/opsllama/commit/73cb96528c8ce2c6023b240e8825b24538d2b42a))
* **security:** warn on external Ollama host and add external-LLM SDK deny-list test ([2a67d7c](https://github.com/opsllama/opsllama/commit/2a67d7cd5f1e37801817722873e9e74af9540fc8))
* **skills:** add SKILL.md discovery and read_skill tool ([835e799](https://github.com/opsllama/opsllama/commit/835e799d523b6bca209c16d2fa3ef06d58c80368))
* **skills:** mandatory turn-1 runbook lookup and six example runbooks ([1ef7fcf](https://github.com/opsllama/opsllama/commit/1ef7fcf16afc733ab116c8fdc01efc3467d42375))
* **telemetry:** add --otel-protocol, --otel-headers, and --otel-sample-ratio flags ([#87](https://github.com/opsllama/opsllama/issues/87)) ([e753364](https://github.com/opsllama/opsllama/commit/e753364f9b64f5803752b8da1d119889447276f6))
* **telemetry:** add proxy support for OTLP gRPC exporters ([#293](https://github.com/opsllama/opsllama/issues/293)) ([#371](https://github.com/opsllama/opsllama/issues/371)) ([1d9d2c1](https://github.com/opsllama/opsllama/commit/1d9d2c10e399dbecf69bfe84bf1040d6ab0aa152))
* **telemetry:** bridge log/slog to OTel logs SDK via otelslog ([#100](https://github.com/opsllama/opsllama/issues/100)) ([2c734cb](https://github.com/opsllama/opsllama/commit/2c734cbf07376c626c6f71c828b92d66b9bf09dc)), closes [#7](https://github.com/opsllama/opsllama/issues/7)
* **telemetry:** implement span hierarchy, log scrubbing, contract tests, and resolve SonarCloud complexity issues ([#143](https://github.com/opsllama/opsllama/issues/143)) ([5725ca2](https://github.com/opsllama/opsllama/commit/5725ca2cd521ea9aeddb28025256b4c229d00b42)), closes [#12](https://github.com/opsllama/opsllama/issues/12)


### Bug Fixes

* **agent,k8s,mcp,cli:** harden GKE/Grafana diagnostics, context defaults, and Prometheus auth ([713626e](https://github.com/opsllama/opsllama/commit/713626e0449a185fb00afc2cc37d7cc3835c856e))
* **agent:** clarify final_report schema semantics and parallel tool batching ([7ba4884](https://github.com/opsllama/opsllama/commit/7ba48841308c8ff2f4c7467f2f91735f0a5c9a57))
* **agent:** context summarization no longer triggers BudgetError before history is compressed ([#211](https://github.com/opsllama/opsllama/issues/211)) ([05bd02a](https://github.com/opsllama/opsllama/commit/05bd02afaf6a35563b11ba81e52a198d6e718d7d)), closes [#189](https://github.com/opsllama/opsllama/issues/189)
* **agent:** enforce MaxContextTokens against estimated active context after summarisation ([#231](https://github.com/opsllama/opsllama/issues/231)) ([#235](https://github.com/opsllama/opsllama/issues/235)) ([517796a](https://github.com/opsllama/opsllama/commit/517796acacaa664d56047dfac9685eedd4452976))
* **agent:** force final_report after consecutive breaker_open turns ([de34abc](https://github.com/opsllama/opsllama/commit/de34abc9f1f95c083e41f28a3281652388917f48))
* **agent:** short-circuit final-report nudge when iteration budget is exhausted ([#86](https://github.com/opsllama/opsllama/issues/86)) ([007eb32](https://github.com/opsllama/opsllama/commit/007eb3244d8f672030e8fe49d87049d7c3db03e9)), closes [#48](https://github.com/opsllama/opsllama/issues/48)
* **agent:** synchronize Budget struct for concurrent tool execution ([#294](https://github.com/opsllama/opsllama/issues/294)) ([#325](https://github.com/opsllama/opsllama/issues/325)) ([c899e20](https://github.com/opsllama/opsllama/commit/c899e203cd6411ec3f0121fd3eb6d43b0970c7ed))
* **audit,cli:** surface stderr drops, per-type warning limits, accurate messages ([#456](https://github.com/opsllama/opsllama/issues/456)) ([5548082](https://github.com/opsllama/opsllama/commit/5548082819c5fdb15b9d6b3c2a08df0dcbcef549))
* **audit:** define FILE_READ_ATTRIBUTES locally; add cross-build CI ([#458](https://github.com/opsllama/opsllama/issues/458)) ([77803b6](https://github.com/opsllama/opsllama/commit/77803b6a3904472062fc67838bc9e6c48161c0ed))
* **audit:** enforce 0600 permissions on existing audit log files (fixes [#401](https://github.com/opsllama/opsllama/issues/401)) ([edbf858](https://github.com/opsllama/opsllama/commit/edbf858b1a3d3b44a18fc106c308010f409d9933))
* **chart:** add CronJob, fix bundled Ollama non-root HOME, and expand RBAC/skills/MCP ([91c6568](https://github.com/opsllama/opsllama/commit/91c65684bbec2682a9c81daa5d4092e33eae12df))
* **ci:** support multi-label RUNNER via fromJSON ([#93](https://github.com/opsllama/opsllama/issues/93)) ([#108](https://github.com/opsllama/opsllama/issues/108)) ([64499ff](https://github.com/opsllama/opsllama/commit/64499ff86ed03a5323c15a61540ac7f7a4f277b9))
* clear Sonar main issues and remove golangci-lint exclusions ([#110](https://github.com/opsllama/opsllama/issues/110)) ([a2ccdc3](https://github.com/opsllama/opsllama/commit/a2ccdc338a5e151b43834c7688fd8f3d4f4aefc9))
* **cli,skills:** support in-cluster kubeconfig and ConfigMap skill symlinks ([b531388](https://github.com/opsllama/opsllama/commit/b5313882e16bc3f6c1fe5f34d41a46915556a729))
* **clients:** scrub credentials and passwords from tracing transport and body errors ([#183](https://github.com/opsllama/opsllama/issues/183)) ([2b1b039](https://github.com/opsllama/opsllama/commit/2b1b0390bba1602325d585884203a47a231aee0e)), closes [#102](https://github.com/opsllama/opsllama/issues/102)
* **cli:** parse a bare Ollama host as a scheme-relative URL ([b08959d](https://github.com/opsllama/opsllama/commit/b08959de77e03066046d19f79f0c16147ec4645b))
* **cli:** remove duplicate 'describe cluster' prefix in DescribeCluster error chain ([#209](https://github.com/opsllama/opsllama/issues/209)) ([2fc11b0](https://github.com/opsllama/opsllama/commit/2fc11b09209f69d8bcc13a69a754bc7ff8558857)), closes [#187](https://github.com/opsllama/opsllama/issues/187)
* **cloudwatch:** reuse timer in pollQueryResults to avoid per-poll timer leak ([#315](https://github.com/opsllama/opsllama/issues/315)) ([#324](https://github.com/opsllama/opsllama/issues/324)) ([7222528](https://github.com/opsllama/opsllama/commit/7222528df80a858d9632ec160469125df97f0861))
* **config:** declare secret fields in registry and redact URL userinfo (fixes [#413](https://github.com/opsllama/opsllama/issues/413)) ([f7eac71](https://github.com/opsllama/opsllama/commit/f7eac716a55f1905578a03345f76dd2e4529cb20))
* **config:** register enable-elasticache in config field registry ([#246](https://github.com/opsllama/opsllama/issues/246)) ([c25c2ca](https://github.com/opsllama/opsllama/commit/c25c2ca550e509ddf9b1005a3056388782738e35))
* correct misleading AWS_SECRET_ACCESS_KEY test case in ScrubRedact ([#105](https://github.com/opsllama/opsllama/issues/105)) ([902afae](https://github.com/opsllama/opsllama/commit/902afae70a8a8a48979eaf10dfd6e129d8ea95fa)), closes [#98](https://github.com/opsllama/opsllama/issues/98)
* **deps:** bump Go to 1.26.11 and patch OTel, x/net, x/crypto, and gRPC advisories ([c208781](https://github.com/opsllama/opsllama/commit/c2087819acdb5d24690eb7df0c277aaf73cb7d54))
* **deps:** bump the go directive to 1.26.6 to close 8 stdlib advisories ([#472](https://github.com/opsllama/opsllama/issues/472)) ([e91484a](https://github.com/opsllama/opsllama/commit/e91484ae27d727d3054028ed26a37c74110a2e84))
* **dynamodb:** drop the computed slice capacity in latency metrics ([1037daa](https://github.com/opsllama/opsllama/commit/1037daa4782f110744fff4b036c8cd932ff2b2f2))
* handle and count audit write/marshal failures ([#402](https://github.com/opsllama/opsllama/issues/402)) ([#423](https://github.com/opsllama/opsllama/issues/423)) ([9954ae5](https://github.com/opsllama/opsllama/commit/9954ae582fb9fb23f7b34ce1e5585d35d6c809f7))
* **helm:** correct applyManifestIfNotEmpty doc comment and clarify error contract ([#218](https://github.com/opsllama/opsllama/issues/218)) ([f5d5c81](https://github.com/opsllama/opsllama/commit/f5d5c816e276878dcce934b339b5a331492eea1f)), closes [#195](https://github.com/opsllama/opsllama/issues/195)
* **helm:** propagate request context through Helm secrets storage driver ([d448f52](https://github.com/opsllama/opsllama/commit/d448f5256cccaba845c4c414b7b6d855d7999d13))
* **helm:** propagate request context through RESTMapper discovery transport ([af6f466](https://github.com/opsllama/opsllama/commit/af6f46658d586a3bac076cac6df883cea0a6acb2))
* **k8s:** cap pod list page size and validate continue token in pagination tests ([#184](https://github.com/opsllama/opsllama/issues/184)) ([0410e1c](https://github.com/opsllama/opsllama/commit/0410e1cc8a4ac1d4c22a29c94d39261ef969b7bc)), closes [#95](https://github.com/opsllama/opsllama/issues/95)
* **k8s:** hint previous=false when previous pod logs are empty ([5024099](https://github.com/opsllama/opsllama/commit/50240995dd956ed99c356d91700598873ff7da81))
* **k8s:** map non-context errors in rollout_undo via TryMapKubeError (closes [#162](https://github.com/opsllama/opsllama/issues/162)) ([#174](https://github.com/opsllama/opsllama/issues/174)) ([a61f487](https://github.com/opsllama/opsllama/commit/a61f4874d173434051ec87a558a0b2410fbe6377))
* **k8s:** propagate context cancellation from io.ReadFull in GetPodLogsTool ([#53](https://github.com/opsllama/opsllama/issues/53)) ([9396ba3](https://github.com/opsllama/opsllama/commit/9396ba3293d08f2f37b97e8a91b66b2c9b3dbc7e)), closes [#17](https://github.com/opsllama/opsllama/issues/17)
* **k8s:** return descriptive summary for rollout_undo domain errors ([#210](https://github.com/opsllama/opsllama/issues/210)) ([70eb247](https://github.com/opsllama/opsllama/commit/70eb24791715952dae7bfa0e5a638b396b366d5d)), closes [#206](https://github.com/opsllama/opsllama/issues/206)
* **k8s:** surface CreationTimestamp in event output when FirstTimestamp/LastTimestamp are zero ([#219](https://github.com/opsllama/opsllama/issues/219)) ([22594f4](https://github.com/opsllama/opsllama/commit/22594f4a9e40ac715f12d78cfc71e57a602d2e8c)), closes [#205](https://github.com/opsllama/opsllama/issues/205)
* **k8s:** surface Running NotReady pods, service selectors, and workload pod labels ([768595c](https://github.com/opsllama/opsllama/commit/768595ce44bbb9cc7d1fcc7e26fbf7719631a4d5))
* **lint:** annotate deprecated otelaws import in aws client ([f5a3f38](https://github.com/opsllama/opsllama/commit/f5a3f3857f78f9f23ca0e377932874d8082bbd5f))
* **lint:** restrict forbidigo exec-ban to internal/tools and internal/agent ([#217](https://github.com/opsllama/opsllama/issues/217)) ([67eb210](https://github.com/opsllama/opsllama/commit/67eb210465f9cd3f502e537da9444d0219e200d0)), closes [#188](https://github.com/opsllama/opsllama/issues/188)
* **msk:** require topic for consumer-lag metrics ([#273](https://github.com/opsllama/opsllama/issues/273)) ([#323](https://github.com/opsllama/opsllama/issues/323)) ([4d1b95f](https://github.com/opsllama/opsllama/commit/4d1b95f5afc8295d272f97815d57fbcc9eed9695))
* **preflight:** propagate trace context on Kubernetes /version probe ([5c31381](https://github.com/opsllama/opsllama/commit/5c3138108b4b3135f2fba7cb2fa949c6076279a0))
* **preflight:** report prometheus_available separately from metrics-server ([e65a600](https://github.com/opsllama/opsllama/commit/e65a60029637ebd559d3d92724d8957541a94afd))
* **prometheus:** fall back to __name__ label values when /api/v1/metadata is empty ([76c8707](https://github.com/opsllama/opsllama/commit/76c870754d8ed0d5aa36aa5ce2d667365508e2a3))
* **prometheus:** quote metric names in series selectors ([0680bb4](https://github.com/opsllama/opsllama/commit/0680bb4f8e89bcadec4eb1441c8fcf49bdba9d7d))
* **release:** repair both release workflows after their first run on main ([#469](https://github.com/opsllama/opsllama/issues/469)) ([8990fe4](https://github.com/opsllama/opsllama/commit/8990fe46a6475083f57fa51eb82ead8fca3907b7))
* **release:** replace the blocked SLSA reusable workflow; close the test gap ([#473](https://github.com/opsllama/opsllama/issues/473)) ([d74f99a](https://github.com/opsllama/opsllama/commit/d74f99a06b2c54448afa858761a7990b4d9b54b7))
* **release:** stop release-please mangling Chart.yaml; drop third-party action ([#471](https://github.com/opsllama/opsllama/issues/471)) ([1497dd7](https://github.com/opsllama/opsllama/commit/1497dd71811817e9c1d5911cd55fa64452af73ff))
* **sanitize:** redact quoted secret values and well-known token prefixes (fixes [#411](https://github.com/opsllama/opsllama/issues/411)) ([7d59357](https://github.com/opsllama/opsllama/commit/7d5935772da4ae1a7d77651fcb348adcde978258))
* scrub raw Kubernetes error strings inside MapKubeError ([#412](https://github.com/opsllama/opsllama/issues/412)) ([#422](https://github.com/opsllama/opsllama/issues/422)) ([459b05f](https://github.com/opsllama/opsllama/commit/459b05fd5547e1575dea104671d94a477d03e8ac))
* **security:** confine gated write tools to resolved namespace scope ([#322](https://github.com/opsllama/opsllama/issues/322)) ([#370](https://github.com/opsllama/opsllama/issues/370)) ([dbbea08](https://github.com/opsllama/opsllama/commit/dbbea08e805be4b07adbf2cdd09dc4db5be8649f))
* **security:** harden --log-file open against TOCTOU symlink swap ([#175](https://github.com/opsllama/opsllama/issues/175)) ([ee63e60](https://github.com/opsllama/opsllama/commit/ee63e606bf64f98b2591565546a023ce409c3054))
* **telemetry:** fall back to stderr when log-file chmod fails; guard perm test ([#181](https://github.com/opsllama/opsllama/issues/181)) ([eb1d1e5](https://github.com/opsllama/opsllama/commit/eb1d1e5f61c2c386c4cd2c9c1ff53925b3287829)), closes [#159](https://github.com/opsllama/opsllama/issues/159)
* **telemetry:** isolate per-run metrics with service.instance.id and buffer config warnings ([4e5eb11](https://github.com/opsllama/opsllama/commit/4e5eb119ba87779c57f7c7e8793483958747ca62))
* **telemetry:** scrub local slog sink exactly once with OTLP export enabled ([#224](https://github.com/opsllama/opsllama/issues/224)) ([f54c9e4](https://github.com/opsllama/opsllama/commit/f54c9e4fe45c809674623b11378d7e9f6f087504)), closes [#156](https://github.com/opsllama/opsllama/issues/156)
* **telemetry:** stop fanoutHandler from emitting per-record stderr noise when OTLP exporter is down ([#173](https://github.com/opsllama/opsllama/issues/173)) ([a0609e1](https://github.com/opsllama/opsllama/commit/a0609e13ff96d9e9946fc2c711b443b1676e8e93)), closes [#163](https://github.com/opsllama/opsllama/issues/163)
* **tools:** size the log output hint so it can actually be reserved ([#462](https://github.com/opsllama/opsllama/issues/462)) ([c5fc970](https://github.com/opsllama/opsllama/commit/c5fc970680ee4bf20555b5af7ac1e184ad24ac1f))


### Performance Improvements

* **agent:** add pre-execution byte budget check to skip expensive tools ([#373](https://github.com/opsllama/opsllama/issues/373)) ([9c63816](https://github.com/opsllama/opsllama/commit/9c63816d2b7efef1ca46f961b5f45f37ce4b5597))
* **agent:** cache tool outputs within a single run keyed by EquivalentCallKey ([#283](https://github.com/opsllama/opsllama/issues/283)) ([#375](https://github.com/opsllama/opsllama/issues/375)) ([b8cbc80](https://github.com/opsllama/opsllama/commit/b8cbc80267677916f6cca5541d3fbceb5ce773a4))
* **agent:** execute independent tool calls in parallel ([#279](https://github.com/opsllama/opsllama/issues/279)) ([#369](https://github.com/opsllama/opsllama/issues/369)) ([34f9705](https://github.com/opsllama/opsllama/commit/34f970513ecc318cde11ac7be0b5e3269bd3709a))
* **agent:** truncate tool log body before scrubbing; cap truncateLogBody output size ([#223](https://github.com/opsllama/opsllama/issues/223)) ([09a56cb](https://github.com/opsllama/opsllama/commit/09a56cb35efead15ed0e12547f65bd51c42e7bc6)), closes [#160](https://github.com/opsllama/opsllama/issues/160)
* **aws:** batch metric queries across RDS metric tools into single GetMetricData call ([#281](https://github.com/opsllama/opsllama/issues/281)) ([#376](https://github.com/opsllama/opsllama/issues/376)) ([25dc4d4](https://github.com/opsllama/opsllama/commit/25dc4d4516dd15e6d36f9d35aaf29d5a19cda52a))
* **dynamodb:** batch CloudWatch GetMetricData via FetchMetrics ([#264](https://github.com/opsllama/opsllama/issues/264)) ([033b172](https://github.com/opsllama/opsllama/commit/033b17244461fddde3006f53e7d8fbafb509e77a)), closes [#256](https://github.com/opsllama/opsllama/issues/256)
* **ecs:** merge two sequential GetMetricData calls via FetchMetricsBulk ([#407](https://github.com/opsllama/opsllama/issues/407)) ([#439](https://github.com/opsllama/opsllama/issues/439)) ([40bfb17](https://github.com/opsllama/opsllama/commit/40bfb1787e7f1b3c0f13d809c2456d53499cd9d8))
* **k8s:** decouple Kubernetes API page size from user result limit in pod listing tools ([#220](https://github.com/opsllama/opsllama/issues/220)) ([c168716](https://github.com/opsllama/opsllama/commit/c168716e0b51f95a3024a4005993479b03adb3f7)), closes [#201](https://github.com/opsllama/opsllama/issues/201)
* **k8s:** optimize Kubernetes list tools to avoid unbounded fetches ([#403](https://github.com/opsllama/opsllama/issues/403)) ([#435](https://github.com/opsllama/opsllama/issues/435)) ([cbad613](https://github.com/opsllama/opsllama/commit/cbad6130f1c256d0b795a4804a88ecb34aa6a73f))
* **k8s:** parallelize overview gathers with errgroup ([#406](https://github.com/opsllama/opsllama/issues/406)) ([#438](https://github.com/opsllama/opsllama/issues/438)) ([b82d4d0](https://github.com/opsllama/opsllama/commit/b82d4d0b15b6c4a79e97f645bbc5f749b4c87342))
* **ollama:** dispatch tool calls incrementally from streaming response ([#280](https://github.com/opsllama/opsllama/issues/280)) ([#374](https://github.com/opsllama/opsllama/issues/374)) ([b6ae2d8](https://github.com/opsllama/opsllama/commit/b6ae2d83e67586cb98fa0f6668a3a4fc0e743950))
* **ollama:** memoize built tool schema list ([#405](https://github.com/opsllama/opsllama/issues/405)) ([#434](https://github.com/opsllama/opsllama/issues/434)) ([2a32ddb](https://github.com/opsllama/opsllama/commit/2a32ddbd82b83ab31b9e497b6d0eca5184684608))
* **ollama:** optimize chat response assembly in chatNonStream ([#404](https://github.com/opsllama/opsllama/issues/404)) ([#436](https://github.com/opsllama/opsllama/issues/436)) ([f84961e](https://github.com/opsllama/opsllama/commit/f84961ea5b5f898f6f8a615e2fb1727717c95be7))
* pre-allocate slices when upper bound is known ([#358](https://github.com/opsllama/opsllama/issues/358)) ([7b5bef2](https://github.com/opsllama/opsllama/commit/7b5bef2ad36877a6c745643e1ff6dc89ce52ae0a))
* **sanitize:** optimize ScrubRedact with pre-filtered single-pass scan ([#288](https://github.com/opsllama/opsllama/issues/288)) ([#421](https://github.com/opsllama/opsllama/issues/421)) ([339f5ce](https://github.com/opsllama/opsllama/commit/339f5ceec2432789c4b88519e1743052ff86b68b))
* **tools:** eliminate double-marshal cycle in TruncateForModel ([#372](https://github.com/opsllama/opsllama/issues/372)) ([289ef99](https://github.com/opsllama/opsllama/commit/289ef998a7fbea3d74d92ec0f02586ff048399af)), closes [#284](https://github.com/opsllama/opsllama/issues/284)
* **tools:** reuse shared http.Client in DoHTTPWithLimit ([#354](https://github.com/opsllama/opsllama/issues/354)) ([8039501](https://github.com/opsllama/opsllama/commit/8039501ad9684a81301fca7d508c24453ef6da54)), closes [#309](https://github.com/opsllama/opsllama/issues/309)


### Documentation

* add project badges to the README ([d1c43ac](https://github.com/opsllama/opsllama/commit/d1c43ac0a4f7180ac78668af05447fc2f7811088))
* air-gapped deployment guide with model bootstrap script ([#363](https://github.com/opsllama/opsllama/issues/363)) ([365ac4e](https://github.com/opsllama/opsllama/commit/365ac4e59dc25301ba1d500c68715be10fb8efd2)), closes [#299](https://github.com/opsllama/opsllama/issues/299)
* describe local-only Ollama use, tested models and budget defaults ([a9f6eab](https://github.com/opsllama/opsllama/commit/a9f6eab69b28255ddac1f3d884c44893221b40ce))
* drop the Go Report Card and Go Reference badges ([f0dbdf4](https://github.com/opsllama/opsllama/commit/f0dbdf439fcc32123dfbcadb85e427f1c5d5ba03))
* meet OpenSSF Best Practices silver ([#503](https://github.com/opsllama/opsllama/issues/503)) ([0577f07](https://github.com/opsllama/opsllama/commit/0577f07c5b497c1d656858656bfa8f0cc14899ba))
* **models:** add qwen4:35b-a3b-q4_K_M to tested models ([1bb7da5](https://github.com/opsllama/opsllama/commit/1bb7da5afec72a91646768a0dd81fad0c463eca5))
* **observability:** add Grafana starter dashboard and OTel quickstart ([486f1cc](https://github.com/opsllama/opsllama/commit/486f1ccd057232553137123ad730146c16a696c2))
* **oss:** add community health files, security policy, and OSS workflows ([e6fbe99](https://github.com/opsllama/opsllama/commit/e6fbe9902ffcaed7e9ca90456d6ad840bb60717e))
* README documents prerequisites, env vars, and how to run locally. ([c50662b](https://github.com/opsllama/opsllama/commit/c50662bf6325f530fee2a9cae36bb64a164a8ba2))
* **readme:** remove planned telemetry roadmap details ([#50](https://github.com/opsllama/opsllama/issues/50)) ([80bbd11](https://github.com/opsllama/opsllama/commit/80bbd1195e57e24f904895b8241f0371de0b3ed8))
* **readme:** sync tool catalog, capability gates, and multi-cluster/async docs ([#165](https://github.com/opsllama/opsllama/issues/165)) ([21b2f8c](https://github.com/opsllama/opsllama/commit/21b2f8c49c95e625906521b795ec04e8a22e3ce1))
* refresh README tools list and condense capability gates ([#268](https://github.com/opsllama/opsllama/issues/268)) ([2d5ed2c](https://github.com/opsllama/opsllama/commit/2d5ed2c0318e60964ece3dc12989757bc325a563))
* replace the GitHub Pages site with Markdown docs ([d66625d](https://github.com/opsllama/opsllama/commit/d66625d4e478e43313bfcde657760e552335d906))
* **site:** update and add GitHub Pages landing page ([b326bcc](https://github.com/opsllama/opsllama/commit/b326bcccdf81eef4c93fd8838273a54b05789822))
* **tools:** document the #nosec G704 SSRF suppression in DoHTTPWithLimit ([#169](https://github.com/opsllama/opsllama/issues/169)) ([91236c7](https://github.com/opsllama/opsllama/commit/91236c7200f57687cae51d53fc71a24c573398a9))


### Build System

* **deps:** bump actions/checkout from 4 to 6 ([#36](https://github.com/opsllama/opsllama/issues/36)) ([1858575](https://github.com/opsllama/opsllama/commit/18585754e7436f6799e9a5639221030062fd1a96))
* **deps:** bump actions/checkout from 6.0.2 to 6.0.3 ([#258](https://github.com/opsllama/opsllama/issues/258)) ([a5606a1](https://github.com/opsllama/opsllama/commit/a5606a10ee797dcd7e8c080801c6cd8d6c53bf28))
* **deps:** bump actions/download-artifact from 4.3.0 to 8.0.1 ([#34](https://github.com/opsllama/opsllama/issues/34)) ([8e8db4f](https://github.com/opsllama/opsllama/commit/8e8db4f0fee8e8f0f0cc0527c953c14b53909f77))
* **deps:** bump actions/setup-go from 5 to 6 ([#89](https://github.com/opsllama/opsllama/issues/89)) ([dc9cbbd](https://github.com/opsllama/opsllama/commit/dc9cbbd9e876e288c24bb0a56133307b4b3469b8))
* **deps:** bump actions/upload-artifact from 4.6.2 to 7.0.1 ([#37](https://github.com/opsllama/opsllama/issues/37)) ([f6e6d12](https://github.com/opsllama/opsllama/commit/f6e6d127641d649cd6859f0d66c41911c535892a))
* **deps:** bump codecov/codecov-action from 5.5.4 to 6.0.0 ([#38](https://github.com/opsllama/opsllama/issues/38)) ([a3e29d6](https://github.com/opsllama/opsllama/commit/a3e29d686793a9f1dbf90be87c11606054a74b01))
* **deps:** bump codecov/codecov-action from 6.0.0 to 6.0.1 ([#119](https://github.com/opsllama/opsllama/issues/119)) ([e7f9c7b](https://github.com/opsllama/opsllama/commit/e7f9c7b21f01a1e96ef3b9cce6ef77772a96e63e))
* **deps:** bump distroless/static-debian12 from `d093aa3` to `d75cdd7` ([#498](https://github.com/opsllama/opsllama/issues/498)) ([8e941db](https://github.com/opsllama/opsllama/commit/8e941db192421ca8afa60c2e18ae7c70ba0fe117))
* **deps:** bump github.com/aws/aws-sdk-go-v2 from 1.41.9 to 1.41.11 ([#262](https://github.com/opsllama/opsllama/issues/262)) ([91839ee](https://github.com/opsllama/opsllama/commit/91839ee241ae9c80ff1711832227cb7c54b70b68))
* **deps:** bump github.com/aws/aws-sdk-go-v2/config ([#43](https://github.com/opsllama/opsllama/issues/43)) ([6d1a4e7](https://github.com/opsllama/opsllama/commit/6d1a4e772f88dfd0ca347d126a4b410f4638f73b))
* **deps:** bump github.com/aws/aws-sdk-go-v2/config from 1.32.17 to 1.32.18 ([#145](https://github.com/opsllama/opsllama/issues/145)) ([d5a5b5e](https://github.com/opsllama/opsllama/commit/d5a5b5e7627a60747c78e8cdafde84f573c79965))
* **deps:** bump github.com/aws/aws-sdk-go-v2/credentials ([#41](https://github.com/opsllama/opsllama/issues/41)) ([5d5a022](https://github.com/opsllama/opsllama/commit/5d5a022961e2d374bf34a58bdc3441cc6965d25d))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs ([#263](https://github.com/opsllama/opsllama/issues/263)) ([748e702](https://github.com/opsllama/opsllama/commit/748e70225d849cac580748e018afa8406814becc))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs ([#444](https://github.com/opsllama/opsllama/issues/444)) ([15f80fb](https://github.com/opsllama/opsllama/commit/15f80fb2300cefa0f99c81a974f2d06145b13692))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/ec2 ([#337](https://github.com/opsllama/opsllama/issues/337)) ([2fd1207](https://github.com/opsllama/opsllama/commit/2fd1207d4300825939c318c6c79207496dbd4a12))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/ec2 ([#443](https://github.com/opsllama/opsllama/issues/443)) ([4deda32](https://github.com/opsllama/opsllama/commit/4deda32edba85fe00ff803f8c7e00a2f51d31892))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/ecs ([#431](https://github.com/opsllama/opsllama/issues/431)) ([bf254a7](https://github.com/opsllama/opsllama/commit/bf254a7900ccccb685dbfd212b09a642bbdb49c3))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/eks ([#146](https://github.com/opsllama/opsllama/issues/146)) ([8645825](https://github.com/opsllama/opsllama/commit/8645825106354ef38a6a7e039ee8c6d1d3107c50))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/eks ([#90](https://github.com/opsllama/opsllama/issues/90)) ([b8f3c72](https://github.com/opsllama/opsllama/commit/b8f3c7243937160e744d9dc4484227d8df83f9ca))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/elasticache ([#468](https://github.com/opsllama/opsllama/issues/468)) ([a7aa416](https://github.com/opsllama/opsllama/commit/a7aa416bc99bab16aa34f09dd1e170df46e1093e))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2 ([#336](https://github.com/opsllama/opsllama/issues/336)) ([d2abf4f](https://github.com/opsllama/opsllama/commit/d2abf4faf19e62e92d20a532dab612b107d2aed8))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/opensearch ([#445](https://github.com/opsllama/opsllama/issues/445)) ([c588a05](https://github.com/opsllama/opsllama/commit/c588a056e44d47d3750da4e0a88396197468b3b3))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/pi ([#261](https://github.com/opsllama/opsllama/issues/261)) ([1baddbf](https://github.com/opsllama/opsllama/commit/1baddbfa7595fdc34d74831a371fc196ea5e0c4d))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/rds ([#442](https://github.com/opsllama/opsllama/issues/442)) ([d02c8e6](https://github.com/opsllama/opsllama/commit/d02c8e6e3858c7346ba2f496aeb551192756974e))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/sqs ([#259](https://github.com/opsllama/opsllama/issues/259)) ([66246c7](https://github.com/opsllama/opsllama/commit/66246c755eece9ad2e730805f765d06e16427281))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/sqs ([#380](https://github.com/opsllama/opsllama/issues/380)) ([13306b2](https://github.com/opsllama/opsllama/commit/13306b21f6d49e644b96fa5618a2e47976929a36))
* **deps:** bump github.com/aws/aws-sdk-go-v2/service/sts ([#39](https://github.com/opsllama/opsllama/issues/39)) ([8891478](https://github.com/opsllama/opsllama/commit/8891478525533e909a335e88cb18128e504f6781))
* **deps:** bump github.com/aws/smithy-go from 1.26.0 to 1.27.0 ([#260](https://github.com/opsllama/opsllama/issues/260)) ([f9f3a76](https://github.com/opsllama/opsllama/commit/f9f3a7665514c91eb11486af2899ee8b1e39d810))
* **deps:** bump github.com/ollama/ollama from 0.22.1 to 0.23.0 ([#42](https://github.com/opsllama/opsllama/issues/42)) ([5c7c162](https://github.com/opsllama/opsllama/commit/5c7c16293819e0ca5863514c3862dd4eb055bc67))
* **deps:** bump github.com/ollama/ollama from 0.23.0 to 0.24.0 ([#124](https://github.com/opsllama/opsllama/issues/124)) ([16c36ed](https://github.com/opsllama/opsllama/commit/16c36edb03b24663e5233b39cc449bfb9fe53732))
* **deps:** bump github.com/prometheus/common from 0.67.5 to 0.68.1 ([#382](https://github.com/opsllama/opsllama/issues/382)) ([6539d68](https://github.com/opsllama/opsllama/commit/6539d687e2900d2c2a811ed61067e7cb192304db))
* **deps:** bump github/codeql-action from 3 to 4 ([#35](https://github.com/opsllama/opsllama/issues/35)) ([e35812f](https://github.com/opsllama/opsllama/commit/e35812f5671e9bf179176ce590d46fc642dc3cbe))
* **deps:** bump github/codeql-action from 4.35.4 to 4.36.0 ([#144](https://github.com/opsllama/opsllama/issues/144)) ([87172a8](https://github.com/opsllama/opsllama/commit/87172a88d80d3df55f9402ddfd49900b09a9cdb1))
* **deps:** bump github/codeql-action from 4.36.0 to 4.36.1 ([#257](https://github.com/opsllama/opsllama/issues/257)) ([7b47f6e](https://github.com/opsllama/opsllama/commit/7b47f6eff725e7d849ba7229df16a041eba2caa4))
* **deps:** bump github/codeql-action from v4.35.4 to v4.35.5 ([#120](https://github.com/opsllama/opsllama/issues/120)) ([9489a0c](https://github.com/opsllama/opsllama/commit/9489a0c9b4ece80cfd68e35346e5530093939ad6))
* **deps:** bump github/codeql-action in the actions group ([#330](https://github.com/opsllama/opsllama/issues/330)) ([2ee0134](https://github.com/opsllama/opsllama/commit/2ee013483fc184e1203fbcf93c0b739bff929ca0))
* **deps:** bump go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-sdk-go-v2/otelaws ([#467](https://github.com/opsllama/opsllama/issues/467)) ([ac2992c](https://github.com/opsllama/opsllama/commit/ac2992cd557d1a295a642429110533403d381a16))
* **deps:** bump go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc ([#379](https://github.com/opsllama/opsllama/issues/379)) ([17d0c05](https://github.com/opsllama/opsllama/commit/17d0c051229134380927c85e5f960e1230711181))
* **deps:** bump go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp ([#338](https://github.com/opsllama/opsllama/issues/338)) ([028c892](https://github.com/opsllama/opsllama/commit/028c89223d223c82161fc36f41ef474c7b247aa8))
* **deps:** bump go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc ([#432](https://github.com/opsllama/opsllama/issues/432)) ([42e32c4](https://github.com/opsllama/opsllama/commit/42e32c4e566e62f7d5752ca2db864c3b961d54ab))
* **deps:** bump go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp ([#381](https://github.com/opsllama/opsllama/issues/381)) ([292def8](https://github.com/opsllama/opsllama/commit/292def8a7e7b3e42afb84bddbf8fb31114195d0a))
* **deps:** bump go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc ([#339](https://github.com/opsllama/opsllama/issues/339)) ([078456c](https://github.com/opsllama/opsllama/commit/078456c05cdca51c66ccf4cc21d4627a83d36428))
* **deps:** bump go.opentelemetry.io/otel/trace from 1.44.0 to 1.45.0 ([#465](https://github.com/opsllama/opsllama/issues/465)) ([c5e42d5](https://github.com/opsllama/opsllama/commit/c5e42d51cd33b27928842b647af3dfbaac8bda03))
* **deps:** bump golang from `dd13904` to `6c84d96` ([#497](https://github.com/opsllama/opsllama/issues/497)) ([c2d9e83](https://github.com/opsllama/opsllama/commit/c2d9e83c2ba030a33cef52f3d6ba4d50487c698d))
* **deps:** bump google.golang.org/grpc from 1.82.1 to 1.83.0 ([#466](https://github.com/opsllama/opsllama/issues/466)) ([89f90a1](https://github.com/opsllama/opsllama/commit/89f90a1fc4e5317fdd22e34ac9476260c4f0c6a9))
* **deps:** bump k8s.io/api from 0.36.0 to 0.36.1 ([#122](https://github.com/opsllama/opsllama/issues/122)) ([72915bd](https://github.com/opsllama/opsllama/commit/72915bdc1d75604b10d2b0e2fa6e88261c731f6a))
* **deps:** bump k8s.io/client-go from 0.36.0 to 0.36.1 ([#125](https://github.com/opsllama/opsllama/issues/125)) ([851a0bf](https://github.com/opsllama/opsllama/commit/851a0bf3e04b9039cb8bb59011ddadbe16d660c1))
* **deps:** bump k8s.io/metrics from 0.36.0 to 0.36.1 ([#126](https://github.com/opsllama/opsllama/issues/126)) ([c7afb9a](https://github.com/opsllama/opsllama/commit/c7afb9a48715f04c02f735540f51f78ec5c1bf6b))
* **deps:** bump SonarSource/sonarqube-scan-action from 6.0.0 to 8.0.0 ([#88](https://github.com/opsllama/opsllama/issues/88)) ([f3924be](https://github.com/opsllama/opsllama/commit/f3924be5746273ff2963832535f71680d201e812))
* **deps:** bump SonarSource/sonarqube-scan-action from 8.0.0 to 8.1.0 ([#121](https://github.com/opsllama/opsllama/issues/121)) ([6565a43](https://github.com/opsllama/opsllama/commit/6565a43b901d41ca358fd6efb7907761ceb9bbd2))
* **deps:** bump the actions group across 1 directory with 15 updates ([#499](https://github.com/opsllama/opsllama/issues/499)) ([ac34f65](https://github.com/opsllama/opsllama/commit/ac34f656201cb58c80bc358b6f63b161dafa3729))
* **deps:** bump the actions group across 1 directory with 2 updates ([#433](https://github.com/opsllama/opsllama/issues/433)) ([e8a1218](https://github.com/opsllama/opsllama/commit/e8a1218d94ad0d1b6a9fe958463b35947c9d2fb6))
* **deps:** bump the actions group across 1 directory with 8 updates ([#453](https://github.com/opsllama/opsllama/issues/453)) ([575f627](https://github.com/opsllama/opsllama/commit/575f62704f80fd31f4ca1fa8df8f30c368c1c01e))
* **deps:** bump the actions group with 2 updates ([#377](https://github.com/opsllama/opsllama/issues/377)) ([f61bb41](https://github.com/opsllama/opsllama/commit/f61bb41f319e0543659e300ce8f27541255502cb))
* **deps:** bump the actions group with 3 updates ([#463](https://github.com/opsllama/opsllama/issues/463)) ([3a05a0c](https://github.com/opsllama/opsllama/commit/3a05a0c023132e4d6bc266142f644a317cd6a654))
* **deps:** bump the patches group across 1 directory with 10 updates ([#455](https://github.com/opsllama/opsllama/issues/455)) ([6b36fb8](https://github.com/opsllama/opsllama/commit/6b36fb8facdf3c1336f9362029ab0355b7fa3144))
* **deps:** bump the patches group with 11 updates ([#334](https://github.com/opsllama/opsllama/issues/334)) ([936d46a](https://github.com/opsllama/opsllama/commit/936d46a08bc361a60eb9f1c733d73a3d29ab1c1d))
* **deps:** bump the patches group with 13 updates ([#378](https://github.com/opsllama/opsllama/issues/378)) ([020aa54](https://github.com/opsllama/opsllama/commit/020aa549570ffa4b08fc6a32c94d683655a3904d))
* **deps:** bump the patches group with 6 updates ([#464](https://github.com/opsllama/opsllama/issues/464)) ([632b660](https://github.com/opsllama/opsllama/commit/632b6606a0e185202cfe9b4caf7d14bfc0d27ecc))
* **deps:** bump the patches group with 7 updates ([#428](https://github.com/opsllama/opsllama/issues/428)) ([56ee03c](https://github.com/opsllama/opsllama/commit/56ee03c6d594f035bf9f30873663bac233156f68))


### Miscellaneous

* release 1.0.0 ([b3d23ef](https://github.com/opsllama/opsllama/commit/b3d23ef7cb4bfbb671d00690ce3c741914dcfbd6))

## Changelog

All notable changes to this project are documented in this file.

This project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html)
and uses [Conventional Commits](https://www.conventionalcommits.org/). Releases are
automated with [release-please](https://github.com/googleapis/release-please).
