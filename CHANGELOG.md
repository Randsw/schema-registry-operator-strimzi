## [1.26.5](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.26.4...1.26.5) (2026-12-24)

### ⏩ Performance

* shard mutation testing across parallel CI jobs ([#412](https://github.com/Randsw/schema-registry-operator-strimzi/issues/412)) ([7a2831e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/7a2831ecb8b66f933dafbd99921775d892d3d41f))

## [1.26.4](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.26.3...1.26.4) (2026-12-24)

### ⏩ Performance

* speed up mutation testing with test selection and bounded timeouts ([#411](https://github.com/Randsw/schema-registry-operator-strimzi/issues/411)) ([f5b1118](https://github.com/Randsw/schema-registry-operator-strimzi/commit/f5b1118088f6a78625806e1fb2ccd15cf2656e23))

### 📔 Docs

* document phase 2 and 3 behavior and harden chart CRD test ([#409](https://github.com/Randsw/schema-registry-operator-strimzi/issues/409)) ([f893310](https://github.com/Randsw/schema-registry-operator-strimzi/commit/f893310a45110ce98e2891d7ad69f349589b771f))
* Remove old docs ([981f1bb](https://github.com/Randsw/schema-registry-operator-strimzi/commit/981f1bba02e9a42822bcf4f187c6a292bf57575c))
* Update docs ([acd1b76](https://github.com/Randsw/schema-registry-operator-strimzi/commit/acd1b761e9da21f4d2635f42be2db4ad5a287fba))

### 🧪 Tests

* phase 5 remaining test-quality and e2e expansion ([#410](https://github.com/Randsw/schema-registry-operator-strimzi/issues/410)) ([599889d](https://github.com/Randsw/schema-registry-operator-strimzi/commit/599889da53ec63b3f6583eee5ee72f5cb05e9812))

## [1.26.3](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.26.2...1.26.3) (2026-12-23)

### 🛠 Fixes

* phase 3 certificate and security hardening ([#408](https://github.com/Randsw/schema-registry-operator-strimzi/issues/408)) ([afe7975](https://github.com/Randsw/schema-registry-operator-strimzi/commit/afe79752bd109b0a4c3ec48b1af83bf261ab66ef))

## [1.26.2](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.26.1...1.26.2) (2026-12-23)

### 🛠 Fixes

* phase 2 reconciliation, REST, and watch reliability ([#407](https://github.com/Randsw/schema-registry-operator-strimzi/issues/407)) ([d82b5d2](https://github.com/Randsw/schema-registry-operator-strimzi/commit/d82b5d2a82ddbc5bb611289a73dc82dab05476da))

## [1.26.1](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.26.0...1.26.1) (2026-12-23)

### 🦊 CI/CD

* **deps:** bump github.com/onsi/ginkgo/v2 from 2.37.0 to 2.39.0 ([#402](https://github.com/Randsw/schema-registry-operator-strimzi/issues/402)) ([c926830](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c9268309a7a8c22f7d01edd03985c3ae8c1aefb0))
* **deps:** bump github.com/onsi/ginkgo/v2 from 2.39.0 to 2.39.1 ([#403](https://github.com/Randsw/schema-registry-operator-strimzi/issues/403)) ([a198251](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a1982511aa2f8d77e2d7e5f2c8d5fbc02ea4af52))
* **deps:** bump github.com/onsi/gomega from 1.45.0 to 1.47.0 ([#401](https://github.com/Randsw/schema-registry-operator-strimzi/issues/401)) ([6db6dea](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6db6dea6e0ecf1253e554a2f5f954ae37082900c))
* **deps:** bump github.com/onsi/gomega from 1.47.0 to 1.47.1 ([#404](https://github.com/Randsw/schema-registry-operator-strimzi/issues/404)) ([3a08450](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3a084504e6503bcbfb0632776b53e87a3c0ef9a9))
* verify the Kubernetes 1.32 envtest support floor ([#394](https://github.com/Randsw/schema-registry-operator-strimzi/issues/394)) ([2eb46f1](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2eb46f161add556e067ca9505ab4307701608810))

### 🛠 Fixes

* phase 1 availability and storage correctness ([#406](https://github.com/Randsw/schema-registry-operator-strimzi/issues/406)) ([23f8346](https://github.com/Randsw/schema-registry-operator-strimzi/commit/23f83466fb233833bc1515300948c8f475d9acf2))

### Other

* phase 0 installation and publication integrity ([#405](https://github.com/Randsw/schema-registry-operator-strimzi/issues/405)) ([b6115b1](https://github.com/Randsw/schema-registry-operator-strimzi/commit/b6115b15503bc0ca0060839bae53d42b1d117c15))

## [1.26.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.25.2...1.26.0) (2026-12-20)

### 🚀 Features

* implement per-ordinal multi-replica HTTPS ([#393](https://github.com/Randsw/schema-registry-operator-strimzi/issues/393)) ([d1661c9](https://github.com/Randsw/schema-registry-operator-strimzi/commit/d1661c93acfefa4674906681790bc52ce2a811b0))

## [1.25.2](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.25.1...1.25.2) (2026-12-20)

### 🛠 Fixes

* add operator HA defaults and explicit lease lock ([#392](https://github.com/Randsw/schema-registry-operator-strimzi/issues/392)) ([b238fd9](https://github.com/Randsw/schema-registry-operator-strimzi/commit/b238fd9e46f21c9926f533fd6bfb18869dd51d57))

## [1.25.1](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.25.0...1.25.1) (2026-12-20)

### 🛠 Fixes

* align Strimzi compatibility baseline to 1.4.0 ([#391](https://github.com/Randsw/schema-registry-operator-strimzi/issues/391)) ([a3268a3](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a3268a384bc231ac0f368e24ee54d481ac7a2a66))

## [1.25.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.24.0...1.25.0) (2026-12-19)

### 🚀 Features

* phase 5 maintainability and status surfacing ([#390](https://github.com/Randsw/schema-registry-operator-strimzi/issues/390)) ([9cdade5](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9cdade5bb4483a72394a9bf9ab4bd613196bb0a7))

## [1.24.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.23.3...1.24.0) (2026-12-19)

### 🧪 Tests

* phase 3 test suite expansion and hygiene ([#388](https://github.com/Randsw/schema-registry-operator-strimzi/issues/388)) ([e650e22](https://github.com/Randsw/schema-registry-operator-strimzi/commit/e650e22be3ca81819214867b3773a69ae492c27d))

### 🚀 Features

* phase 4 e2e expansion and resilience ([#389](https://github.com/Randsw/schema-registry-operator-strimzi/issues/389)) ([6b52061](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6b52061ed68e068f9b77ae5b2140407d2d7f7b5b))

## [1.23.3](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.23.2...1.23.3) (2026-12-19)

### 🛠 Fixes

* phase 2 security and Strimzi integration hardening ([#387](https://github.com/Randsw/schema-registry-operator-strimzi/issues/387)) ([3c95ef7](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3c95ef7b5a0187d4d71ed578c109f8f5ee3bd168))

## [1.23.2](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.23.1...1.23.2) (2026-12-19)

### 🦊 CI/CD

* **deps:** bump github.com/onsi/ginkgo/v2 from 2.35.0 to 2.36.0 ([#379](https://github.com/Randsw/schema-registry-operator-strimzi/issues/379)) ([bd443b9](https://github.com/Randsw/schema-registry-operator-strimzi/commit/bd443b9b8ea3ed243f32c451a51f15493260189d))
* **deps:** bump github.com/onsi/ginkgo/v2 from 2.36.0 to 2.37.0 ([#385](https://github.com/Randsw/schema-registry-operator-strimzi/issues/385)) ([1ba0d22](https://github.com/Randsw/schema-registry-operator-strimzi/commit/1ba0d22c6d87c8ecb11043e055e737221ae5d217))
* **deps:** bump github.com/onsi/gomega from 1.44.0 to 1.45.0 ([#378](https://github.com/Randsw/schema-registry-operator-strimzi/issues/378)) ([3ca1706](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3ca1706d3f684316fa664aee33c7f4fc3354695e))
* **deps:** bump github.com/scholzj/strimzi-go from 0.12.0 to 0.12.1 ([#383](https://github.com/Randsw/schema-registry-operator-strimzi/issues/383)) ([143ffaa](https://github.com/Randsw/schema-registry-operator-strimzi/commit/143ffaa4e3ab8687ad2a9e551d18e62c42679b9e))
* **deps:** bump k8s.io/apiextensions-apiserver from 0.37.3 to 0.37.4 ([#382](https://github.com/Randsw/schema-registry-operator-strimzi/issues/382)) ([c689f58](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c689f580c641b2eb473ccf2c53f9c52c59b9cf7f))

### 🛠 Fixes

* phase 1 critical bug fixes and failure handling ([#386](https://github.com/Randsw/schema-registry-operator-strimzi/issues/386)) ([59a6eda](https://github.com/Randsw/schema-registry-operator-strimzi/commit/59a6eda68eccf31229e85ac355ee19ac659cf812))

## [1.23.1](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.23.0...1.23.1) (2026-12-12)

### 🛠 Fixes

* **chart:** only pass --enable-schema-registry-rest when enabled; widen e2e warm-up ([#377](https://github.com/Randsw/schema-registry-operator-strimzi/issues/377)) ([38d00e8](https://github.com/Randsw/schema-registry-operator-strimzi/commit/38d00e83b6493cc2d92e991eba54a787605865da))

## [1.23.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.22.0...1.23.0) (2026-12-12)

### 🚀 Features

* phase 5 — functional readiness roadmap ([#376](https://github.com/Randsw/schema-registry-operator-strimzi/issues/376)) ([c2cd912](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c2cd91254bc9320536848c290cf882165ac70e9a))

## [1.22.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.21.6...1.22.0) (2026-12-12)

### 🧪 Tests

* phase 3 — suite expansion ([#374](https://github.com/Randsw/schema-registry-operator-strimzi/issues/374)) ([bab0e63](https://github.com/Randsw/schema-registry-operator-strimzi/commit/bab0e63c8b6dbf7bf562aa7ef0b54cdd59dc1626))

### 🚀 Features

* phase 4 — cert-manager integration ([#375](https://github.com/Randsw/schema-registry-operator-strimzi/issues/375)) ([3176989](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3176989471871d831e4c986d616dfda662a256a7))

## [1.21.6](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.21.5...1.21.6) (2026-12-12)

### 🛠 Fixes

* phase 2 — Strimzi integration hardening ([#373](https://github.com/Randsw/schema-registry-operator-strimzi/issues/373)) ([31b4c59](https://github.com/Randsw/schema-registry-operator-strimzi/commit/31b4c59929a40576bab6223e79929e20b6cfe4de))

## [1.21.5](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.21.4...1.21.5) (2026-12-12)

### 🧪 Tests

* **phase-5:** harden CI and expand regression coverage ([#370](https://github.com/Randsw/schema-registry-operator-strimzi/issues/370)) ([ea51c45](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ea51c4597b2a8c86c5a231a3bd03af23adf2ba98))
* **phase-5b:** deferred e2e matrix additions ([#371](https://github.com/Randsw/schema-registry-operator-strimzi/issues/371)) ([d0cc634](https://github.com/Randsw/schema-registry-operator-strimzi/commit/d0cc6342bf059ddaf1774936668f8f9fa580607a))

### 🛠 Fixes

* phase 1 — correctness, security & diagnosability ([#372](https://github.com/Randsw/schema-registry-operator-strimzi/issues/372)) ([bfad1bc](https://github.com/Randsw/schema-registry-operator-strimzi/commit/bfad1bcc820f4befd47418e1026fb42195af1617))

## [1.21.4](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.21.3...1.21.4) (2026-12-10)

### 🛠 Fixes

* **phase-4:** API validation and operational quality ([#369](https://github.com/Randsw/schema-registry-operator-strimzi/issues/369)) ([0b2dd57](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0b2dd57ad6b752086aebab0c9f002af0e6a879dd))

## [1.21.3](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.21.2...1.21.3) (2026-12-10)

### 🛠 Fixes

* **phase-3:** HA safety, storage preflight, network and pod security ([#368](https://github.com/Randsw/schema-registry-operator-strimzi/issues/368)) ([54a95d5](https://github.com/Randsw/schema-registry-operator-strimzi/commit/54a95d58150aa26ca95531c423d876e9ce061d90))

## [1.21.2](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.21.1...1.21.2) (2026-12-10)

### 🛠 Fixes

* **phase-2:** Strimzi discovery and rotation convergence ([#367](https://github.com/Randsw/schema-registry-operator-strimzi/issues/367)) ([a6a0aa3](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a6a0aa35dccecd4f855da77783ac3bb58e6193e8))

## [1.21.1](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.21.0...1.21.1) (2026-12-09)

### 🦊 CI/CD

* **deps:** bump github.com/onsi/ginkgo/v2 from 2.34.0 to 2.35.0 ([#351](https://github.com/Randsw/schema-registry-operator-strimzi/issues/351)) ([5d35fe7](https://github.com/Randsw/schema-registry-operator-strimzi/commit/5d35fe7567f0a5fe4d462cbda107f5bef16def56))
* **deps:** bump github.com/pavlo-v-chernykh/keystore-go/v4 ([#353](https://github.com/Randsw/schema-registry-operator-strimzi/issues/353)) ([e22e27f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/e22e27fa1fb705db1bad053cbaca301bca7d6264))
* **deps:** bump k8s.io/apiextensions-apiserver from 0.37.2 to 0.37.3 ([#349](https://github.com/Randsw/schema-registry-operator-strimzi/issues/349)) ([27a17f9](https://github.com/Randsw/schema-registry-operator-strimzi/commit/27a17f98a3443eea06b881c5cd585a36662a1b2f))
* **deps:** bump software.sslmate.com/src/go-pkcs12 from 0.7.4 to 0.8.0 ([#352](https://github.com/Randsw/schema-registry-operator-strimzi/issues/352)) ([01216bc](https://github.com/Randsw/schema-registry-operator-strimzi/commit/01216bc114e0fc6be3b9c978f9a026896c7ed40b))

### 🛠 Fixes

* **phase-1:** critical correctness and deterministic outages ([#366](https://github.com/Randsw/schema-registry-operator-strimzi/issues/366)) ([f641fe0](https://github.com/Randsw/schema-registry-operator-strimzi/commit/f641fe0c4f7f1d38befb34ed83654197e7f8e783))

### Other

* **phase-0:** change control and safety preparation ([#365](https://github.com/Randsw/schema-registry-operator-strimzi/issues/365)) ([4be6ea6](https://github.com/Randsw/schema-registry-operator-strimzi/commit/4be6ea6c71bfd3e04b28f88ef69afbf27f67419f))

## [1.21.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.20.3...1.21.0) (2026-11-26)

### ⚠ BREAKING CHANGES

* the CRD no longer serves strimziregistryoperator.randsw.code/v1alpha1; StrimziSchemaRegistry resources must use apiVersion strimziregistryoperator.randsw.code/v1beta1.

### :scissors: Refactor

* **controller:** inject the Kafka watch mapper behind an accessor (P3.7) ([#340](https://github.com/Randsw/schema-registry-operator-strimzi/issues/340)) ([607e371](https://github.com/Randsw/schema-registry-operator-strimzi/commit/607e3716c380efc57f887a6172b1a18d38545b93))

### 🧪 Tests

* phase 1 — delete redundant and unit-covered test scenarios ([#341](https://github.com/Randsw/schema-registry-operator-strimzi/issues/341)) ([d375377](https://github.com/Randsw/schema-registry-operator-strimzi/commit/d37537715a528f17d649d298c5042e7a24aa42f6))
* phase 2 — consolidate duplicate test specs ([#342](https://github.com/Randsw/schema-registry-operator-strimzi/issues/342)) ([d0e1dde](https://github.com/Randsw/schema-registry-operator-strimzi/commit/d0e1dde513199a2791153952192db215d9d542ea))
* phase 3+4 — downgrade client-library assertions, deflake SCRAM truststore, poll ownership settle ([#343](https://github.com/Randsw/schema-registry-operator-strimzi/issues/343)) ([101b998](https://github.com/Randsw/schema-registry-operator-strimzi/commit/101b998a76d7d7d61ccb9ed4787cb168ac7ded04))
* phase 5 — new envtest scenarios and nil-status crash fix ([#344](https://github.com/Randsw/schema-registry-operator-strimzi/issues/344)) ([d5e2c5a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/d5e2c5a1ed3da6dc603dcd9fad6a9bd747a92425))
* phase 6 — real CA rotation and multi-CR e2e scenarios ([#345](https://github.com/Randsw/schema-registry-operator-strimzi/issues/345)) ([8ca8c5a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/8ca8c5a175b647d21cf8fac718bd5cf0b4ced00d))

### 🚀 Features

* promote StrimziSchemaRegistry CRD from v1alpha1 to v1beta1 ([#346](https://github.com/Randsw/schema-registry-operator-strimzi/issues/346)) ([33d3070](https://github.com/Randsw/schema-registry-operator-strimzi/commit/33d307005fe435f6f344458d622231053807c09d))

## [1.20.3](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.20.2...1.20.3) (2026-11-26)

### 🛠 Fixes

* **security:** complete phase 2 audit hardening ([#339](https://github.com/Randsw/schema-registry-operator-strimzi/issues/339)) ([c999ac4](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c999ac47828f6a47dbb6110ca0572477acefd3d5))

## [1.20.2](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.20.1...1.20.2) (2026-11-25)

### 🛠 Fixes

* validate keystores, drop no-op finalizer and fixed TLS requeue, prove watch convergence ([#338](https://github.com/Randsw/schema-registry-operator-strimzi/issues/338)) ([a7e78dd](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a7e78dd46ccc04654870fa310cd4d888cf7b008d))

## [1.20.1](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.20.0...1.20.1) (2026-11-25)

### :scissors: Refactor

* drop the dead error branches in computeSpecHash ([#328](https://github.com/Randsw/schema-registry-operator-strimzi/issues/328)) ([e5f0db5](https://github.com/Randsw/schema-registry-operator-strimzi/commit/e5f0db50c55da824f166443bd912d49e97846639))

### 🦊 CI/CD

* **deps:** bump github.com/prometheus/common from 0.72.0 to 0.74.0 ([#336](https://github.com/Randsw/schema-registry-operator-strimzi/issues/336)) ([b42cd02](https://github.com/Randsw/schema-registry-operator-strimzi/commit/b42cd022bdcc0d1bef0cc725ad11d64ad8d31f71))
* **deps:** bump sigs.k8s.io/controller-runtime from 0.25.2 to 0.25.3 ([#327](https://github.com/Randsw/schema-registry-operator-strimzi/issues/327)) ([d7e903f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/d7e903f65b69db341fb0f6b6046d397a80a0c880))

### 🧪 Tests

* cover SetupWithManager watch wiring against a real envtest manager ([#315](https://github.com/Randsw/schema-registry-operator-strimzi/issues/315)) ([517b468](https://github.com/Randsw/schema-registry-operator-strimzi/commit/517b468c6b08401b7097ff3d6bb33b6546184bc1))
* cover the certProcessor p12/expiry error paths and the controller skip path ([#319](https://github.com/Randsw/schema-registry-operator-strimzi/issues/319)) ([3cfdccf](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3cfdccf1248c59df1edc7c119784806c979fcf61))
* cover the Reconcile API-error paths with fake-client interceptors ([#317](https://github.com/Randsw/schema-registry-operator-strimzi/issues/317)) ([2ea8b8e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2ea8b8e5f29a3818088caf0c7feeb4dd58706e68))
* cover the rotation and drift error paths and the legacy-mount migration ([#320](https://github.com/Randsw/schema-registry-operator-strimzi/issues/320)) ([fb267e6](https://github.com/Randsw/schema-registry-operator-strimzi/commit/fb267e6cc43912d7094dd23f5b18f2ef0721f0f0))
* cover the watch pipeline and the Service transition in envtest ([#329](https://github.com/Randsw/schema-registry-operator-strimzi/issues/329)) ([e335154](https://github.com/Randsw/schema-registry-operator-strimzi/commit/e335154955ae21a3a81c71bf754a2189814ff465))
* fail the controller suite cleanly when Strimzi CRD download fails ([#314](https://github.com/Randsw/schema-registry-operator-strimzi/issues/314)) ([1da8cdb](https://github.com/Randsw/schema-registry-operator-strimzi/commit/1da8cdb0bc7495f71d29ea01760b1fe34a59d7b4))
* phase 1 — NetworkPolicy and drift-normalization coverage ([#331](https://github.com/Randsw/schema-registry-operator-strimzi/issues/331)) ([7c1db1c](https://github.com/Randsw/schema-registry-operator-strimzi/commit/7c1db1c3348fd061d021322c3a382bcdce568955))
* phase 2 — rotation, TLS-expiry, GC and certProcessor error branches ([#332](https://github.com/Randsw/schema-registry-operator-strimzi/issues/332)) ([30e903d](https://github.com/Randsw/schema-registry-operator-strimzi/commit/30e903d852e6bb44185ff3537f7aa198f4abf4f6)), closes [#1](https://github.com/Randsw/schema-registry-operator-strimzi/issues/1)
* phase 3 — e2e anti-pattern fixes ([#333](https://github.com/Randsw/schema-registry-operator-strimzi/issues/333)) ([ff208e9](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ff208e9839e3b4f64d0c9ff1fda50cea549d717d))
* phase 4 — e2e scenario expansion ([#334](https://github.com/Randsw/schema-registry-operator-strimzi/issues/334)) ([000e15a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/000e15a9622cd6e7b5309f0ea7df83e85af90705))
* pin the certificate renewal and recheck boundary conditions ([#321](https://github.com/Randsw/schema-registry-operator-strimzi/issues/321)) ([8a3b279](https://github.com/Randsw/schema-registry-operator-strimzi/commit/8a3b27966f862d1ec1c1ee1c77a1b8bfc02e9b0c))
* trim the four low-value tests flagged by the audit ([#322](https://github.com/Randsw/schema-registry-operator-strimzi/issues/322)) ([bbf8d68](https://github.com/Randsw/schema-registry-operator-strimzi/commit/bbf8d68c58ac3ffd2e3d553b298f493b1c3457b6))
* **e2e:** cover NetworkPolicy enforcement and the NodePort Service ([#325](https://github.com/Randsw/schema-registry-operator-strimzi/issues/325)) ([0716a41](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0716a416d4a275a04e608de7c4778f672069739d))
* **e2e:** cover the PKCS12 keystore type and the configuration passthrough ([#324](https://github.com/Randsw/schema-registry-operator-strimzi/issues/324)) ([b9eae7e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/b9eae7eb288cef098d790c7a36226cfea409cb7a))
* **e2e:** cover the user-provided TLS secret feature (JKS and PEM shapes) ([#318](https://github.com/Randsw/schema-registry-operator-strimzi/issues/318)) ([a02d999](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a02d999a2693961edf1848f687adf633f752310e))
* **e2e:** retry the first REST calls through the Kafka leader-election warm-up ([#316](https://github.com/Randsw/schema-registry-operator-strimzi/issues/316)) ([f27414b](https://github.com/Randsw/schema-registry-operator-strimzi/commit/f27414b7d74b6cb99cd4b773c766e410bf9cc82b))
* **e2e:** verify the operator metrics endpoint end to end ([#326](https://github.com/Randsw/schema-registry-operator-strimzi/issues/326)) ([fc4cba8](https://github.com/Randsw/schema-registry-operator-strimzi/commit/fc4cba8c1e2fcc9cd85541725a8f4fac531f9c30))
* **phase-0:** drop dead-weight tests and exclude generated code from coverage ([#330](https://github.com/Randsw/schema-registry-operator-strimzi/issues/330)) ([c4fae3f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c4fae3f1fce73932cc61006a0dd7a609e10ced9e))

### 🛠 Fixes

* **controller:** map Kafka CR events via strimzi.io/cluster label value ([#337](https://github.com/Randsw/schema-registry-operator-strimzi/issues/337)) ([66029b7](https://github.com/Randsw/schema-registry-operator-strimzi/commit/66029b749b49c649e56bc61e19b4ded0c7bff0a9))

### Other

* rename the misleading test-e2e target and align the envtest default ([#323](https://github.com/Randsw/schema-registry-operator-strimzi/issues/323)) ([962fccd](https://github.com/Randsw/schema-registry-operator-strimzi/commit/962fccd1a068c93bf6fad2b912ced0cf4d7a7b49))
* **ci:** enforce filtered coverage gate ([#335](https://github.com/Randsw/schema-registry-operator-strimzi/issues/335)) ([e8d9f50](https://github.com/Randsw/schema-registry-operator-strimzi/commit/e8d9f5036e1ddc5203200c9db3664f953601eaa5))

## [1.20.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.19.1...1.20.0) (2026-11-17)

### :scissors: Refactor

* **certprocessor:** drop the keytool/openssl exec infrastructure ([02d1de1](https://github.com/Randsw/schema-registry-operator-strimzi/commit/02d1de18844bdc9b7992dc528d5fecf376d2e669))

### 📔 Docs

* update keystore documentation for the pure-Go pipeline ([585a114](https://github.com/Randsw/schema-registry-operator-strimzi/commit/585a114cdc74ec3d07a11e5a093cc89be0352935))

### 🦊 CI/CD

* **docker:** migrate the operator image to distroless ([5db4c47](https://github.com/Randsw/schema-registry-operator-strimzi/commit/5db4c4774886a0fa21a9027c43a67e20160a4cb0))

### 🧪 Tests

* **certprocessor:** inspect controller JKS fixtures in Go ([9f17057](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9f17057423d1f6cc854c30ae467cb6ea0cef89fd))
* **certprocessor:** pin the pure-Go keystore password semantics ([b428a2c](https://github.com/Randsw/schema-registry-operator-strimzi/commit/b428a2cfcaabe5305422be6349c67e434fe574ca))
* **certprocessor:** replace subprocess pipeline tests with pure-Go JKS verification ([7e57af0](https://github.com/Randsw/schema-registry-operator-strimzi/commit/7e57af0c49cc30b1d37a3456c69d48e478914b78))

### 🚀 Features

* **certprocessor:** convert user TLS PEM secrets to JKS in Go ([9672795](https://github.com/Randsw/schema-registry-operator-strimzi/commit/96727958b200bbd7e86e96061117b2ecd2adbf47))
* **certprocessor:** encode JKS keystores in Go ([087df1b](https://github.com/Randsw/schema-registry-operator-strimzi/commit/087df1bc5adc4f4fc5d3e640c056eb356ecbdc2c))
* **certprocessor:** encode JKS truststores in Go ([647960e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/647960e5908c2437e225816e8c6fd271a3e15ba0))
* **certprocessor:** encode the REST API TLS keystore in Go ([2aa10e6](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2aa10e60613604fa52287cc1bb899a1bbf8a7e8b))
* **certprocessor:** parse keystore expiry in Go ([6b892c6](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6b892c6b4f20712da4e531636d80bc3e8cf3fca1))

## [1.19.1](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.19.0...1.19.1) (2026-11-17)

### 🛠 Fixes

* **chart:** derive resource names from fullname and qualify cluster-scoped RBAC ([a82b704](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a82b704e88d2a0c41d9945edefbc741426fb44f5))
* **chart:** gate role bindings on the role's enabled flag ([1b63479](https://github.com/Randsw/schema-registry-operator-strimzi/commit/1b63479e3b8aab8fa4b3b361c73135952ed033dd))
* **chart:** raise default memory limits to cover keytool JVM overhead ([3223ea7](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3223ea7d7aa1c5a5a59a1a0704e53ade8bcee5e7))
* **ci:** close test-release path filters and gate deploy/release jobs explicitly ([9648bbe](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9648bbe8b5352423cc19747475007ccb27a8fd64))
* **ci:** stop forcing the latest image tag on prerelease builds ([343a947](https://github.com/Randsw/schema-registry-operator-strimzi/commit/343a947996c41b46925f1363da2c343004d5f4bc))
* **release:** always bump the chart version when the app version changes ([8a63a7b](https://github.com/Randsw/schema-registry-operator-strimzi/commit/8a63a7bf7c2778d49cddc7f0f4328967ffbe5684))

## [1.19.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.18.0...1.19.0) (2026-11-17)

### 📔 Docs

* **readme:** document truststore and endpoint identification requirements ([33b7876](https://github.com/Randsw/schema-registry-operator-strimzi/commit/33b7876d3628a0a90d54334903c17eca7406e601))

### 🚀 Features

* **api:** enforce cross-field invariants via CRD validation rules ([92db20f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/92db20f0d691a43fc3f378dc9435e542c970475d))

### 🛠 Fixes

* **controller:** harden Service reconciliation validation, drift and annotations ([ad5ee42](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ad5ee42584a21d504ba22310fd21ac9794e725ef))
* **controller:** patch only drifted deployment spec fields instead of wholesale replace ([8b8bb12](https://github.com/Randsw/schema-registry-operator-strimzi/commit/8b8bb120920ff70a4265d8f637829f5bdccc7578))
* **controller:** reconcile deployment spec changes before rotation rollouts ([0b8efa9](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0b8efa916132767a93841d11644b90cd51aa9a4d))
* **controller:** report Ready only when the rollout converged and the generation is observed ([054b93b](https://github.com/Randsw/schema-registry-operator-strimzi/commit/054b93b31991971091be64c6baf889f2c9814e18))
* **controller:** reserve ssl.truststore.*, ssl.client.auth and replication-factor config keys ([8b2cbe2](https://github.com/Randsw/schema-registry-operator-strimzi/commit/8b2cbe202a4d34441c64449981d5b1d44a9b8455))
* **controller:** roll mTLS keystore rotation from the jksVersion pod-template annotation ([4a64b8a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/4a64b8a01156296145cf466947343e49376f58e0))
* **controller:** roll SASL and client-auth truststore rotations from pod-template annotations ([f0f4de4](https://github.com/Randsw/schema-registry-operator-strimzi/commit/f0f4de4a96e4ce72b2d573784d0f0b4e5aa759c4))
* **controller:** roll TLS renewal and secret recreation from the tlsVersion annotation ([218ee45](https://github.com/Randsw/schema-registry-operator-strimzi/commit/218ee4583845280751d919253f82b3577ccd86c3))
* **controller:** stop hashing Service metadata and NetworkPolicy enablement ([6fdee3f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6fdee3f7d483095dfa2214e80f8b5d67a4d6db2a))
* **controller:** sync deployment labels and preserve rollout markers on spec patches ([71e765f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/71e765f62d51df688a6dd6b81f905d1010943483))
* **controller:** use TCP probes with configured authentication and widen the startup budget ([3c3712a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3c3712a02d4194a92019bc814d6c414be8024ad5))
* **e2e:** expect admission rejection of clientauth without securehttp ([ead32a2](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ead32a2e82c9f9190369c7c15ac17054658dc78d))

## [1.18.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.17.9...1.18.0) (2026-11-16)

### 🚀 Features

* **certprocessor:** support ECDSA cluster CA keys ([0522a8a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0522a8a8bba516edd5afb5bc92595424bd39c73c)), closes [PKCS#8](https://github.com/Randsw/PKCS/issues/8) [1/PKCS#8](https://github.com/1/PKCS/issues/8) [PKCS#1](https://github.com/Randsw/PKCS/issues/1) [PKCS#8](https://github.com/Randsw/PKCS/issues/8) [PKCS#8](https://github.com/Randsw/PKCS/issues/8)

### 🛠 Fixes

* **certprocessor:** import every CA in multi-cert bundles into the truststore ([320cea2](https://github.com/Randsw/schema-registry-operator-strimzi/commit/320cea2723853d1a28a2b7675feebc16459d110f))
* **certprocessor:** include user CA chain in exported PKCS12 ([3e9df83](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3e9df8376d3dd3db11170cbd343241f1ff632907))
* **certprocessor:** keep full CR name in CSR SANs and clamp CN ([3120afb](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3120afbc39eb9df6e623d043baac9a7ab6b1b0a6))
* **certprocessor:** select the signing CA by key match and validate TLS inputs ([0d52004](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0d52004243e2dd44c25d240a052ee6e135c87ff5))
* **controller:** detect TLS-type and partial PEM user TLS secrets and validate their material ([2454506](https://github.com/Randsw/schema-registry-operator-strimzi/commit/245450695012e0a5f406ba65c63840bcab858a96)), closes [PKCS#1](https://github.com/Randsw/PKCS/issues/1) [PKCS#8](https://github.com/Randsw/PKCS/issues/8)
* **controller:** enqueue reconciliation on cluster CA key secret events ([c12569c](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c12569c426f6ca54d6100472dcf76cb2cb16802d))
* **controller:** garbage-collect orphaned operator-owned secrets ([514572f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/514572f75a66527cec897b83113c8db6c8cba9cb))
* **controller:** reject an empty KafkaUser password when a pre-built PKCS12 keystore is present ([888ce50](https://github.com/Randsw/schema-registry-operator-strimzi/commit/888ce500fd38fc5488370f6c86ac2cdf5c636181))

## [1.17.9](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.17.8...1.17.9) (2026-11-15)

### 🧪 Tests

* **controller:** cover recreation of deleted Service, NetworkPolicy and JKS secret ([8a5124b](https://github.com/Randsw/schema-registry-operator-strimzi/commit/8a5124b1cfbfd1b67681a6cf50c0dab31c04c703))
* **controller:** map secret deletions to the owning CR and cover the watch predicate ([1a5f280](https://github.com/Randsw/schema-registry-operator-strimzi/commit/1a5f280b0adc3085b24d9c29fd18dae0a5307f4e))

### 🛠 Fixes

* **controller:** watch owned Service, NetworkPolicy and secret deletions ([4556caf](https://github.com/Randsw/schema-registry-operator-strimzi/commit/4556caf8e3c4e808bc923d8dee21418f35a9a7ce))

## [1.17.8](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.17.7...1.17.8) (2026-11-15)

### 🧪 Tests

* **controller:** cover finalizer deletion order and legacy finalizer purge ([5d8bb51](https://github.com/Randsw/schema-registry-operator-strimzi/commit/5d8bb514fff9456efc20b4e455ea649b92751c69))

### 🛠 Fixes

* **controller:** check deletion before finalizer migration and purge legacy finalizer on delete ([c14c1c7](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c14c1c777f002d1a55001ea7349d7395bffd3449))

## [1.17.7](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.17.6...1.17.7) (2026-11-15)

### 🧪 Tests

* **chart:** assert the events.k8s.io rule in values and rendered RBAC ([0c0d7f5](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0c0d7f575bd0e26f4f7de2a57bbcde8c6b75ae6c))
* **controller:** assert recorded events carry a non-empty action ([9312535](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9312535da9b8cb8de58fc8b7d0b15cb3b1320e40))
* **controller:** cover remaining event sites and the API-server action ([5164527](https://github.com/Randsw/schema-registry-operator-strimzi/commit/5164527dfd60821e342dafe89f35118f2f040df2))

### 🛠 Fixes

* **controller:** use non-empty action on recorded events ([83c4e7f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/83c4e7fc4d62af5da4a547ffaf8e87b436c398a0))
* **rbac:** grant events.k8s.io events create/patch ([3b078ab](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3b078abde48977776d657b2085bc6a3bd4b462c0))

## [1.17.6](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.17.5...1.17.6) (2026-11-15)

### 🧪 Tests

* **controller:** assert status updates only occur on genuine status changes ([c4c2578](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c4c257807f05ca9fa67adf07294f594f2f9d3164))

### 🛠 Fixes

* **controller:** compare status copies as same type to avoid redundant updates ([20148b5](https://github.com/Randsw/schema-registry-operator-strimzi/commit/20148b5bcaa0c520aead17cfb44d760733f8ac7b))

## [1.17.5](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.17.4...1.17.5) (2026-11-14)

### 📔 Docs

* document RSA-only cluster CA key requirement ([3fe49af](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3fe49af86908b8f4f495f4dfed97d4789f7c13d6)), closes [PKCS#1](https://github.com/Randsw/PKCS/issues/1) [PKCS#8](https://github.com/Randsw/PKCS/issues/8)

### 🛠 Fixes

* **api:** loosen heapopts validation pattern and document accepted form ([860a28a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/860a28aec85188b31f4fca1b8248c8a6ed012787))
* **controller:** correct update log when only the bootstrap address changed ([2ea8619](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2ea86192a0a76756ea2f6f0daa0ae04eddfcc05d))
* **controller:** refuse to adopt a Service owned by another controller ([377695a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/377695abf670be849ca1ee93937e637757394b12))
* **controller:** sanitize version label for digest-pinned images ([0de4f97](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0de4f97f792f799a6cd0245b18cffa2091a98f11))
* **controller:** update instance count metric on early-return paths ([67db152](https://github.com/Randsw/schema-registry-operator-strimzi/commit/67db1526ee29939417fd35ed7ed4493daf3bd0f6))

## [1.17.4](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.17.3...1.17.4) (2026-11-14)

### 🦊 CI/CD

* **chart:** sync chart CRD from generated CRD and add RBAC parity test ([f273524](https://github.com/Randsw/schema-registry-operator-strimzi/commit/f27352464b8a8f012418650705ce91f3e2765a5b))
* **chart:** install Strimzi CRDs before ct install ([8a0dfc9](https://github.com/Randsw/schema-registry-operator-strimzi/commit/8a0dfc9a303dfaf01a1d5972d7400166fd6f1133))

### 🛠 Fixes

* **ci:** stop feature-branch builds from overwriting the latest image tag ([8506e5a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/8506e5aac1c14331097fa5da30510c8bb58c677a))
* **release:** keep chart appVersion in sync with the operator release ([d5e3f4f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/d5e3f4f27ee84dd9fbf5bea4746480763f7c4e09))

### Other

* **deps:** remove dependabot docker entry for chart directory ([b1c9f25](https://github.com/Randsw/schema-registry-operator-strimzi/commit/b1c9f2573873b28a929cda8f756f5afa80752330))

## [1.17.3](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.17.2...1.17.3) (2026-11-14)

### 🛠 Fixes

* **chart:** grant events create/patch to manager role ([9d59d43](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9d59d43f6f5b5342856d25d6d50cf097b2f30a1d))
* **chart:** harden pod securityContext for PSS restricted ([9ab3128](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9ab31283ea649375d32f2d3e3189aef19b0a6138))
* **chart:** remove dead autoscaling values and deployment guard ([3f4efec](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3f4efec4a5a80d07e5f0fba91db3179128db199e))
* **chart:** remove dead manager-config ConfigMap ([8873034](https://github.com/Randsw/schema-registry-operator-strimzi/commit/8873034275b77a828ea6f5890aa0a3a09981f38f))

### Other

* **chart:** bump chart version ([4754b2c](https://github.com/Randsw/schema-registry-operator-strimzi/commit/4754b2cc1431f19a122cb7f6227189153def97b6))

## [1.17.2](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.17.1...1.17.2) (2026-11-13)

### 🧪 Tests

* **controller:** cover stable selector invariance and image-change rollout ([9548d06](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9548d066e3c4985feced8a8801e77d0462cf458e))
* **controller:** cover TLS renewal on cluster CA rotation ([9e50c1a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9e50c1ad9a8c1365cf6d3addec0d39940b10a78d))

### 🛠 Fixes

* **controller:** renew REST API TLS certificate on cluster CA rotation in all modes ([85da049](https://github.com/Randsw/schema-registry-operator-strimzi/commit/85da04945be077e78d6f089eb547e9f5cab049b9))
* **controller:** use stable identity labels in Deployment selector and recreate on legacy selector ([9e451ff](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9e451ff35b1e09ee161e5b4fe27cca9a930f5e8b))

## [1.17.1](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.17.0...1.17.1) (2026-11-13)

### 🛠 Fixes

* **ci:** publish tested branch images when e2e is skipped ([66b1f22](https://github.com/Randsw/schema-registry-operator-strimzi/commit/66b1f22a3d955edf51aeb457963b2b8df01d1196))
* **ci:** unblock semantic-release and make chart-releaser idempotent ([2054ffc](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2054ffc1fb3d91e6fbdd338f7dab6d23eeee8c07))
* **controller:** isolate derived TLS secrets per registry ([fdf61a0](https://github.com/Randsw/schema-registry-operator-strimzi/commit/fdf61a0a67ac9d30441a940522671667ad3c4de8))
* **controller:** reconcile kafka bootstrap changes on unchanged spec ([fb252ab](https://github.com/Randsw/schema-registry-operator-strimzi/commit/fb252abdbf0e75d4423055d9cbaf24794da0517e))
* **controller:** reject multi-replica https with generated certificate ([8b94072](https://github.com/Randsw/schema-registry-operator-strimzi/commit/8b9407298f987f146b77334477570f741e4b2f20))
* **helm:** pin the default operator image version ([250e236](https://github.com/Randsw/schema-registry-operator-strimzi/commit/250e23678003cada54bc0cd7e3d14e7b16d0de9d))
* **helm:** preserve registry CRD on uninstall ([534ff92](https://github.com/Randsw/schema-registry-operator-strimzi/commit/534ff9233c3c0b2c83db68e7278997c2b0eeab85))
* **networkpolicy:** allow inter-instance traffic between replicas ([9a65456](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9a654564bd5364df12b0f619944063383ebbd821))

### Other

* bump tool versions (controller-gen, envtest, golangci-lint, opm, Go alignment, CI actions) ([66275ff](https://github.com/Randsw/schema-registry-operator-strimzi/commit/66275ff7b2746c1a86b5355e7f6a2c1ac969c6f4))

## [1.17.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.16.3...1.17.0) (2026-11-13)


### 📔 Docs

* document spec.replicas HA, namespace-scoped RBAC and the chart role ([3afec58](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3afec585b86ed10bcc297a4a37bf6ecc8a177f7a))


### 🚀 Features

* **helm:** add a namespace-scoped RBAC option ([5863687](https://github.com/Randsw/schema-registry-operator-strimzi/commit/586368700745edaa051a47755b2afedcc3877735))
* **operator:** add spec.replicas for Schema Registry HA ([22e3639](https://github.com/Randsw/schema-registry-operator-strimzi/commit/22e36395c13e1b000bde8e39bcde816b97deae96))


### 🛠 Fixes

* **e2e:** make scenario waits Eventually-based and CR updates conflict-safe ([5743a66](https://github.com/Randsw/schema-registry-operator-strimzi/commit/5743a6638dcc15494bce84fcdd573afd3193048e))

## [1.16.3](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.16.2...1.16.3) (2026-11-13)


### ⚠ BREAKING CHANGES

* **metrics:** the metric strimzi_schema_register_instance_current_count
no longer exists. Update dashboards and alerts to
strimzi_schema_registry_instance_current_count.

Tests: TestRegisterMetricsExposesCorrectedInstanceCountGauge asserts the
corrected name is registered and exposed;
TestInstanceCountGaugeRegisterCleanly asserts the gauge registers into a
fresh registry and exposes its value.

### ⏩ Performance

* **controller:** pre-filter Secret watch events before listing CRs ([09d868a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/09d868a416527784a4df4d7d29e9a695f62505ef))


### 📔 Docs

* **readme:** document Phase 3 behavior changes ([20d6b9b](https://github.com/Randsw/schema-registry-operator-strimzi/commit/20d6b9bd5f5582cfaa8dc6bc32023124eb468613))


### 🛠 Fixes

* **certprocessor:** backdate cert NotBefore and make the RSA key size configurable ([fd116e9](https://github.com/Randsw/schema-registry-operator-strimzi/commit/fd116e9004824d3c7037ca43856051985d785de5))
* **certprocessor:** drop the non-standard .svc.cluster DNS name from CSRs ([06be897](https://github.com/Randsw/schema-registry-operator-strimzi/commit/06be897b73fa23fa20d8f8ffa527ef19b9ff81f4))
* **controller:** announce skipped reconciliation for invalid clientauth combination ([9f65c31](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9f65c31af5d2ebf72371618a0a92f01b86f3436f))
* **controller:** compare Ready against desired replicas and validate status enum ([087d1b2](https://github.com/Randsw/schema-registry-operator-strimzi/commit/087d1b2728fd56e7c398360f97bce3fe42c53e36))
* **controller:** declare the Schema Registry listener port in the pod spec ([e0a2764](https://github.com/Randsw/schema-registry-operator-strimzi/commit/e0a27649e5971d370bd57131787c196d39dc8312))
* **controller:** make the bootstrap server lookup error actionable ([6adbe68](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6adbe68c01adfc7e2d0865d79d5f9b22aa98bd13))
* **controller:** preserve manually scaled replicas across deployment spec updates ([2557c00](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2557c0049f824af128e9af853d370284c77d1321))
* **controller:** preserve NetworkPolicy annotations on update ([c7f18fa](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c7f18fa7103f070cbff24ff08caffbeae7c95b60))
* **controller:** surface reconcile errors in the CR Ready condition ([c14e3a5](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c14e3a559388d8e226499a27956fcd87cceda33c))
* **metrics:** rename instance count metric to the correct spelling ([01aade4](https://github.com/Randsw/schema-registry-operator-strimzi/commit/01aade4a73e03824e93d658d3d7072d29674b9ad))

## [1.16.2](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.16.1...1.16.2) (2026-11-11)


### 📔 Docs

* **readme:** document Phase 2 behavior changes ([693d004](https://github.com/Randsw/schema-registry-operator-strimzi/commit/693d0048c27c603b52700207ec2fc8d2e3c47bb2))
* **readme:** update image references and add supported versions section ([7ac4868](https://github.com/Randsw/schema-registry-operator-strimzi/commit/7ac4868b7848a87dc010d3654e479a5b610a2cb7))


### 🧪 Tests

* **certprocessor:** cover context cancellation, exec timeout and stderr logging ([ce9eb39](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ce9eb399e220e5311067941f0283619f0642f8fa))


### 🛠 Fixes

* **certprocessor:** bind keytool/openssl exec to a context with a timeout ([72fd3e4](https://github.com/Randsw/schema-registry-operator-strimzi/commit/72fd3e4c447614d333563baaa21021beb2701e7e))
* **controller:** emit ConfigKeyOverridden events only on spec change ([181c774](https://github.com/Randsw/schema-registry-operator-strimzi/commit/181c77460d52cca5f637ca036673a75634bfd28f))
* **controller:** merge user pod-template fields instead of discarding them ([ff240c1](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ff240c12304eb05baf723ec6488bedd684842fcf))
* **controller:** schedule periodic requeue for operator-managed TLS cert expiry ([defe247](https://github.com/Randsw/schema-registry-operator-strimzi/commit/defe2474b4b13799a3d283084fc3b1a537317cbd))
* **controller:** update the stale JKS secret in place instead of deleting it ([30b3687](https://github.com/Randsw/schema-registry-operator-strimzi/commit/30b368725378d8c10e0226e90e9824f5b7371f8e))


### Other

* **cleanup:** remove stray test-crd.yaml and dummy release comments ([7c992de](https://github.com/Randsw/schema-registry-operator-strimzi/commit/7c992de75448b51bb11435a948f7967299e91880))
* **e2e:** use cp-schema-registry 8.4.1 image in e2e scenarios ([d2fe140](https://github.com/Randsw/schema-registry-operator-strimzi/commit/d2fe1406718f933e2bb3857590b2ed6df06ec264))
* **registry:** bump cp-schema-registry image to 8.4.1 in samples and tests ([fa3964e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/fa3964ef4e7a64309bf975fc7c46bac1b8ae822a))

## [1.16.1](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.16.0...1.16.1) (2026-11-09)


### :scissors: Refactor

* extract NetworkPolicy DNS egress peers into named constants ([2dbfd7d](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2dbfd7dee18505e21b9364ca4b99ce2819c37dc6))


### 📔 Docs

* document NetworkPolicy DNS assumption ([a932196](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a93219667fd21390f656e561a8d694adbc61d022))
* note env-fed tool passwords, FNV-64a rollout, HeapOpts digits, single-replica enforcement ([f0485fe](https://github.com/Randsw/schema-registry-operator-strimzi/commit/f0485fe98aa08eaba10452e100f31979c366e54c))


### 🦊 CI/CD

* **deps:** Bump docker/login-action from 4.7.0 to 4.8.0 ([87bf096](https://github.com/Randsw/schema-registry-operator-strimzi/commit/87bf096b1a35a0dc152d43f886cd9802f69ee2e9))


### 🛠 Fixes

* feed keytool and openssl passwords via the environment ([62b90a6](https://github.com/Randsw/schema-registry-operator-strimzi/commit/62b90a6ebb8b85916d7d016b57f932575ddcba00))
* look up KafkaUser by name instead of listing the namespace ([efa5ad6](https://github.com/Randsw/schema-registry-operator-strimzi/commit/efa5ad6478cc508422445f441aafee0c13d73665))
* restrict HeapOpts to digits only ([9fd4dc2](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9fd4dc2e06d5a6ac9282bd5d67505e5fb5355edb))
* upgrade spec hash to FNV-64a ([1c6c9e3](https://github.com/Randsw/schema-registry-operator-strimzi/commit/1c6c9e34def4e5053b9851a3b06939c1c9745e70))
* validate KafkaUser secret fields in createMTLSSecret ([64f4e6e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/64f4e6ef1efad3f98bd5858e1f6cc5a0f01c0ed4))


### Other

* sync helm chart CRD with the regenerated HeapOpts pattern ([714a5e1](https://github.com/Randsw/schema-registry-operator-strimzi/commit/714a5e106d1fac11e39fca8f34cca088dd49557c))

## [1.16.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.15.1...1.16.0) (2026-11-09)


### 📔 Docs

* document keystoretype, PEM secret auto-conversion and new TLS properties ([6c77c63](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6c77c63f140b550d9f56cd1e5ef6503db27c1a23))


### 🦊 CI/CD

* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.33.1 to 2.34.0 ([ff15544](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ff15544b2369f5c74fed72fed837b006ebc1f1dd))


### 🧪 Tests

* cover PEM user TLS validation, derived-secret lifecycle and rotation ([1588464](https://github.com/Randsw/schema-registry-operator-strimzi/commit/158846462a186a1ec822f29846bd41a005d4afda))
* envtest for kubernetes.io/tls user secret conversion ([9a07280](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9a07280f2a1040e34e56f6f0c65ae6721813bc99))


### 🚀 Features

* accept kubernetes.io/tls user secrets via derived JKS secrets ([d2cfde6](https://github.com/Randsw/schema-registry-operator-strimzi/commit/d2cfde6ffa4ff6555eb9e5f7124329a1474a5990))
* convert PEM certificates to JKS keystores in certProcessor ([bebe7df](https://github.com/Randsw/schema-registry-operator-strimzi/commit/bebe7dfad0cbf9f7e35af5d03fd249113030d1f3))
* emit non-deprecated Confluent SSL and inter-instance properties ([c6e5b6b](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c6e5b6bac43cf25f18eb0516c9d639ae4d925b72))
* support PKCS12 keystores for user TLS secrets ([2b90ead](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2b90ead4d984c676c1f71c4eda1f53ba2623b257))


### 🛠 Fixes

* align e2e assertions with the non-deprecated SSL client authentication env ([b8590d3](https://github.com/Randsw/schema-registry-operator-strimzi/commit/b8590d3b8d8233222c306979b6f5b7c0039b4f0a))


### Other

* sync helm chart CRD with the regenerated manifests ([4887606](https://github.com/Randsw/schema-registry-operator-strimzi/commit/488760609c8b2910ff467489de9169a7c98b4de4))

## [1.15.1](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.15.0...1.15.1) (2026-11-06)


### 📔 Docs

* document secret self-healing and the Ready condition ([45e22c5](https://github.com/Randsw/schema-registry-operator-strimzi/commit/45e22c556d1333bc2146b7cc0c808bd00d1496b8))


### 🛠 Fixes

* deep-copy the pod template in buildDeploymentSpec ([83b3f43](https://github.com/Randsw/schema-registry-operator-strimzi/commit/83b3f435d3c619338cf50f3c1d7a74dfac7ff08d))
* preserve node ports only for NodePort/LoadBalancer services ([5083020](https://github.com/Randsw/schema-registry-operator-strimzi/commit/508302097b6257b5c04feb66a63572d471e890c5))
* recreate deleted operator-managed -jks and -tls secrets ([5ea1365](https://github.com/Randsw/schema-registry-operator-strimzi/commit/5ea136553f9066f4377b750b4cd6c6a2d19371b9))
* require at least one replica before reporting Ready ([0c6c9b8](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0c6c9b837bc69cae357373d4167b525bbca3a1c7))
* tolerate a missing -jks secret in updateDeployment ([902a3af](https://github.com/Randsw/schema-registry-operator-strimzi/commit/902a3af59ab4db16581a7ee0a659d55ab2d9394b))

## [1.15.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.14.0...1.15.0) (2026-11-06)


### 📔 Docs

* document the user-provided TLS secret contract ([ecfedd7](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ecfedd7be8f833473492ad1f4cca142738fc6e8a))
* **readme:** document the new spec fields and behaviors ([ae450b2](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ae450b2ff6b69e107d25c1b94ee34591beda3cd5))


### 🦊 CI/CD

* **deps:** Bump helm/chart-releaser-action from 1.7.0 to 1.8.0 ([3de7d5c](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3de7d5c998719e0f08adacd458024700c2c46461))
* **deps:** Bump helm/chart-releaser-action from 1.8.0 to 1.9.0 ([bd2ebae](https://github.com/Randsw/schema-registry-operator-strimzi/commit/bd2ebae6b401a2ff1afa2fb19a193033fea074c1))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.37.1 to 0.37.2 ([5a9c32e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/5a9c32eb8c01549a7f92b4fdc00420d6f14872a6))
* skip test/release workflow on semantic-release commits ([952f922](https://github.com/Randsw/schema-registry-operator-strimzi/commit/952f922d29b9ae175ddb0b6476a79a60f285a8f8))


### 🧪 Tests

* cover user TLS secret validation, rotation and watch mapping ([8e88a68](https://github.com/Randsw/schema-registry-operator-strimzi/commit/8e88a68ab5813ffee206c92557a6b85da415a4c3))


### 🚀 Features

* validate and roll user-provided TLS secrets ([d78a01b](https://github.com/Randsw/schema-registry-operator-strimzi/commit/d78a01beb2bc144d4c987066e8b9097173d51e28))

## [1.14.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.13.0...1.14.0) (2026-10-27)


### 🚀 Features

* **api:** service type/port passthrough and cross-namespace NetworkPolicy ingress ([4e1b49e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/4e1b49e33448bf29d080c3b7fb25a608c14f18ea))

## [1.13.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.12.0...1.13.0) (2026-10-27)


### 🚀 Features

* **watches:** reconcile on Kafka and KafkaUser CR changes ([a6a8cff](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a6a8cff10aea2eedfb87339feb1c2337b3ea0ce2))

## [1.12.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.11.9...1.12.0) (2026-10-27)


### 🚀 Features

* **tls:** renew the REST API certificate before it expires ([6182c1b](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6182c1b87875c83413b2f2e5d88f9eeaaf1553a9))


### 🛠 Fixes

* **ci:** do not publish or release before e2e tests finish ([dabb556](https://github.com/Randsw/schema-registry-operator-strimzi/commit/dabb5566cc4fb3f84305013f4d47fdb7296fe13d))

## [1.11.9](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.11.8...1.11.9) (2026-10-27)


### 🛠 Fixes

* **ci:** repair Deploy job publishing, gate semantic-release, e2e on develop, conditional helm bump ([3e799d3](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3e799d3af0d5fedbed4238e789f28d78b4407495))

## [1.11.8](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.11.7...1.11.8) (2026-10-27)


### 🛠 Fixes

* **tls:** update the REST API TLS secret in place instead of delete-then-create ([0ff7fb6](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0ff7fb6d7f0fa9b297ffb31b98d55a1d274c7238))

## [1.11.7](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.11.6...1.11.7) (2026-10-27)


### 🛠 Fixes

* **networkpolicy:** allow DNS egress to kube-dns ([a0bf4b8](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a0bf4b84a8f99107cb95f68537bc8d6563ac99b3))

## [1.11.6](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.11.5...1.11.6) (2026-10-27)


### 🛠 Fixes

* **metrics:** recompute the instance count gauge instead of inc/dec bookkeeping ([42cce33](https://github.com/Randsw/schema-registry-operator-strimzi/commit/42cce330541c816aa10a0192fcdb92a3643efbc4))

## [1.11.5](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.11.4...1.11.5) (2026-10-27)


### 🦊 CI/CD

* **deps:** Bump docker/login-action from 4.6.0 to 4.7.0 ([5bd1d84](https://github.com/Randsw/schema-registry-operator-strimzi/commit/5bd1d8439e4934642e75f76013fc22bf5227a7a3))


### 🛠 Fixes

* **status:** populate the status.status field alongside the Ready condition ([415679c](https://github.com/Randsw/schema-registry-operator-strimzi/commit/415679c2c0d76d1287d195eed308b018b3b06268))

## [1.11.4](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.11.3...1.11.4) (2026-10-26)


### 🛠 Fixes

* **helm:** repair the operator metrics Service ([a2c49da](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a2c49da19020eb1b84e256022574a94811813496))

## [1.11.3](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.11.2...1.11.3) (2026-10-26)


### 🛠 Fixes

* **rbac:** add kafka.strimzi.io kafkas/kafkausers get;list;watch to manager role ([e521071](https://github.com/Randsw/schema-registry-operator-strimzi/commit/e5210716fdc1182c95c4606fd1ae4a45d7c724c3))

## [1.11.2](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.11.1...1.11.2) (2026-10-26)


### 🦊 CI/CD

* **deps:** Bump actions/upload-artifact from 4 to 7 ([182a704](https://github.com/Randsw/schema-registry-operator-strimzi/commit/182a7044055404d9aa7bca36b7eb3f5b49a51f97))
* **deps:** Bump azure/setup-helm from 4 to 5 ([cd8505c](https://github.com/Randsw/schema-registry-operator-strimzi/commit/cd8505c8b6b89933ae3b259017b89aca7219f5d8))
* run e2e only on pull requests and main ([26e6178](https://github.com/Randsw/schema-registry-operator-strimzi/commit/26e617880146f14f87ad514601dbe6b1b5acd836))


### 🛠 Fixes

* **certProcessor:** use per-call temp directories to prevent concurrent-reconcile races ([45abc2b](https://github.com/Randsw/schema-registry-operator-strimzi/commit/45abc2ba216023980516523a2b6d0d0b3ace2a45))

## [1.11.1](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.11.0...1.11.1) (2026-10-22)


### 🧪 Tests

* add kind-based e2e tests for all security protocols with and without client auth ([2d7480d](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2d7480dc50c9da081e07f2a19c3d7d1d2a69868b))


### 🛠 Fixes

* move entityOperator to spec level in e2e Kafka manifests ([7a0b6bc](https://github.com/Randsw/schema-registry-operator-strimzi/commit/7a0b6bcae5610141ba32fd5d6d2c4b56f44d9ce4))
* register the e2e test schema as Avro instead of JSON ([f5fa9f1](https://github.com/Randsw/schema-registry-operator-strimzi/commit/f5fa9f1995432cf2e7805e6278ee251e54cd00d5))
* send service DNS name in the Host header of e2e REST requests ([df28e54](https://github.com/Randsw/schema-registry-operator-strimzi/commit/df28e54db27a2568ec25a8d29149296d0d90cf3f))

## [1.11.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.10.1...1.11.0) (2026-10-21)


### 📔 Docs

* document arbitrary configuration field ([7af6e05](https://github.com/Randsw/schema-registry-operator-strimzi/commit/7af6e05beeaf66004a2367b3d6eaec24b0625d0f))
* document clientauth and REST BASIC/RBAC auth ([ee4750e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ee4750ef1eb0b01b172bb7fbe1475d8f6d012b30))
* document storage and identity parameters ([6233eec](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6233eecc6db9b0cebab4fda511e24f11d5fb31d3))
* observability and single-replica notes ([6ebc4bc](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6ebc4bcdfc20cd025988c3ba0937cd8d7455c778))


### 🦊 CI/CD

* **deps:** Bump github.com/scholzj/strimzi-go from 0.11.0 to 0.12.0 ([bb52453](https://github.com/Randsw/schema-registry-operator-strimzi/commit/bb52453c481be4357a0ac0661a7ffc039dd89618))
* **deps:** Bump software.sslmate.com/src/go-pkcs12 from 0.7.3 to 0.7.4 ([6a2b8d2](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6a2b8d2313341d0c191f8d8625694fcba9f1f2ed))


### 🧪 Tests

* cover clientauth rendering, validation and truststore ([9aa30d4](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9aa30d440aa948d513bf9c25cc8efe7fb1b123a6))
* cover configuration rendering and hashing ([6ddb83a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6ddb83ac94765ec5cec80f86f04f09d849148a24))
* cover phase 4 observability and polish ([973edf9](https://github.com/Randsw/schema-registry-operator-strimzi/commit/973edf99bc25521e8e2709ee78675187ec4261eb))
* cover storage and identity parameter wiring ([43100cb](https://github.com/Randsw/schema-registry-operator-strimzi/commit/43100cbca222f09070b7b9ef3b1c0c62b37111ce))


### 🚀 Features

* regenerate CRD manifests and sync helm chart ([0d7e44f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0d7e44f7706ef2e5d390c65ef5455e75a0603959))
* regenerate CRD manifests and sync helm chart ([c07dbce](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c07dbce9bbb501f6a029c744106c78c0c800a30b))
* regenerate CRD manifests and sync helm chart ([604ae6a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/604ae6aff734eeab0366eec3a776bd4ff9603322))
* regenerate CRD manifests and sync helm chart ([1899f90](https://github.com/Randsw/schema-registry-operator-strimzi/commit/1899f90a2713d12b00263b7811ebf8ae3a89b2f3))
* **api:** add clientauth field ([2db70c2](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2db70c29cf70a5b07a921c2be1eb3142749cc82b))
* **api:** add configuration map field ([7ba7b30](https://github.com/Randsw/schema-registry-operator-strimzi/commit/7ba7b301df3c823408ecf5bdc90e33adb2ac7376))
* **api:** add service passthrough and networkpolicy spec fields ([6c6dacc](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6c6dacca509eb7dd7daedb37d179ea5fe5fdedd8))
* **api:** add storage and identity spec fields ([72dce6b](https://github.com/Randsw/schema-registry-operator-strimzi/commit/72dce6bb8ffb0529441dc6f7f25f3d1fecbdf4f0))
* **controller:** validate clientauth and rotate REST truststore ([7f1057b](https://github.com/Randsw/schema-registry-operator-strimzi/commit/7f1057bb4e28eacea9bb79c997e1a1022c954144))
* **k8s:** render arbitrary configuration with reserved-key protection ([778046a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/778046a140e630d2994e21b269c1b7eb02870ac2))
* **k8s:** render REST mTLS with clientauth ([a5d9857](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a5d9857e950012afa21488f28283f2d3cb72f0e0))
* **k8s:** render service annotations/labels and networkpolicy ([eee2ce9](https://github.com/Randsw/schema-registry-operator-strimzi/commit/eee2ce99c5541e187c912ad99d8ce6d2a4bf8652))
* **k8s:** wire storage/identity params into pod env and spec hash ([0fcc916](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0fcc916fae2ebba4c635c7ef35710123e22aadb6))


### 🛠 Fixes

* bump app and helm chart versions in a single semantic-release commit ([0159184](https://github.com/Randsw/schema-registry-operator-strimzi/commit/015918430c141439c7317c91932ec230b986e00c))
* trigger app and helm chart version bump verification ([7ce029f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/7ce029fbf399216662b04ac49ad1ebdb490e0a52))
* **controller:** rename finalizer with migration ([2424a98](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2424a98beb644434052c8765f07209d15d027cbd))

## [1.10.1](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.10.0...1.10.1) (2026-10-19)


### 🦊 CI/CD

* fix golangci-lint v2 install path ([640c68d](https://github.com/Randsw/schema-registry-operator-strimzi/commit/640c68dc302a0237a79a6ef32356e0f868c2374e))
* **deps:** Bump github.com/prometheus/client_golang ([1bf8e91](https://github.com/Randsw/schema-registry-operator-strimzi/commit/1bf8e91bd356f29ff58cf296d2dfb38003b648e5))
* **deps:** Bump helm/kind-action from 1.15.0 to 1.15.1 ([21fa5a1](https://github.com/Randsw/schema-registry-operator-strimzi/commit/21fa5a1d4ec0d84f06676ee1fc12ee5a0c53e3b7))


### 🧪 Tests

* cover phase 0 correctness fixes ([1afa594](https://github.com/Randsw/schema-registry-operator-strimzi/commit/1afa5948c6723d35b1716e2e27ba8662f8feb117))


### 🛠 Fixes

* **controller:** correct condition reason and message formatting ([359bdf4](https://github.com/Randsw/schema-registry-operator-strimzi/commit/359bdf4d0a28a02c942b240caa31a6dbb8f197ed))
* **k8s:** apply resource defaults per-field ([42c75fd](https://github.com/Randsw/schema-registry-operator-strimzi/commit/42c75fdf4365259f201c53ea6c5520770e835b17))
* **k8s:** remove dead probe initial delays ([5bff905](https://github.com/Randsw/schema-registry-operator-strimzi/commit/5bff9054cf7d65237ed9b7a2d6da5145b424aadc))
* **status:** avoid unconditional status update reconcile hot loop ([866adf4](https://github.com/Randsw/schema-registry-operator-strimzi/commit/866adf4497d0fb31e24727cbc62472ff1eda2dcd))

## [1.10.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.9.3...1.10.0) (2026-10-13)


### 📔 Docs

* document SASL security protocols and add sample CRs (Step 7) ([fe1f9cb](https://github.com/Randsw/schema-registry-operator-strimzi/commit/fe1f9cb353bcdab3c622be9aa1c4bdaa72cb9a7b))
* update README to Strimzi Kafka API v1 ([0f1265e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0f1265e512c107e753655d54fb2692e2d1fb65ea))


### 🦊 CI/CD

* **deps:** Bump docker/login-action from 4 to 4.5.2 ([877ad25](https://github.com/Randsw/schema-registry-operator-strimzi/commit/877ad2508f2873019673a469f1280e58261eab7b))
* **deps:** Bump docker/login-action from 4.5.2 to 4.6.0 ([9ab2752](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9ab2752ffd69df6f5c8f65752fc23445e2418605))
* **deps:** Bump github.com/go-logr/logr from 1.4.3 to 1.4.4 ([750cece](https://github.com/Randsw/schema-registry-operator-strimzi/commit/750cece2cfd777ee6f47c18b78dd5c711dc3a291))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.32.0 to 2.32.1 ([7677a61](https://github.com/Randsw/schema-registry-operator-strimzi/commit/7677a61efc1faf1db2d6f3d7ac1caf470a06b2c3))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.32.1 to 2.32.2 ([cebe3e4](https://github.com/Randsw/schema-registry-operator-strimzi/commit/cebe3e4debcacc5f67e18ae6591ac851ef41fd6b))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.32.2 to 2.33.0 ([54fe845](https://github.com/Randsw/schema-registry-operator-strimzi/commit/54fe8453d77ec0f9e27ce3c9c9e3ccd4b4f79237))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.33.0 to 2.33.1 ([d8d05a6](https://github.com/Randsw/schema-registry-operator-strimzi/commit/d8d05a6699ad9c3d540b1b812585caa73477a37a))
* **deps:** Bump github.com/onsi/gomega from 1.42.1 to 1.43.0 ([d910d9a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/d910d9a8d625dfdeda59ae20899c0f7a42252cc5))
* **deps:** Bump github.com/onsi/gomega from 1.43.0 to 1.43.1 ([eaaf3c5](https://github.com/Randsw/schema-registry-operator-strimzi/commit/eaaf3c58ef6299c8b8b325a682541925c8a24a1f))
* **deps:** Bump github.com/onsi/gomega from 1.43.1 to 1.44.0 ([e5aa984](https://github.com/Randsw/schema-registry-operator-strimzi/commit/e5aa9845200ceaa69a4f2523f93a1927a9f634dc))
* **deps:** Bump github.com/prometheus/client_golang ([84c96c0](https://github.com/Randsw/schema-registry-operator-strimzi/commit/84c96c05ffd8d111f625b6db90a2c5e9a696f866))
* **deps:** Bump github.com/prometheus/client_golang ([1f6a5c6](https://github.com/Randsw/schema-registry-operator-strimzi/commit/1f6a5c655a94f3c4377b39e2a142380fa8824a07))
* **deps:** Bump github.com/scholzj/strimzi-go from 0.10.0 to 0.11.0 ([3ba0789](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3ba07890a4bc2fcc01460fddc2aac9f8d7d87fcf))
* **deps:** Bump github.com/scholzj/strimzi-go from 0.10.0 to 0.11.0 ([0104b7d](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0104b7dc23a625572a2b54441cc537f540350216))
* **deps:** Bump golang from 1.26 to 1.27 ([9c2ea9c](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9c2ea9c5e4f0f3d27b4b58b56e36108b8fe6987d))
* **deps:** Bump helm/chart-testing-action from 2.8.0 to 2.9.0 ([cd0cb48](https://github.com/Randsw/schema-registry-operator-strimzi/commit/cd0cb48f855732ae9ea8419db2157474e7128ed3))
* **deps:** Bump helm/kind-action from 1.14.0 to 1.15.0 ([ccff982](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ccff9827c539c5a577bc63333e5e843346064a42))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.36.2 to 0.36.3 ([ac42489](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ac42489835b3d5f9ca733f9b82c65af22b393289))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.36.3 to 0.36.4 ([997287e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/997287e6796af552b1a9085053b63c6af0d84970))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.36.4 to 0.37.0 ([938c985](https://github.com/Randsw/schema-registry-operator-strimzi/commit/938c98509207527dbad5a5353b3d690f80097d17))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.37.0 to 0.37.1 ([f4fdfde](https://github.com/Randsw/schema-registry-operator-strimzi/commit/f4fdfdebf068a7e4917e7b5903ada2ab6236e18e))
* **deps:** Bump k8s.io/client-go from 0.36.4 to 0.37.0 ([1e6d56d](https://github.com/Randsw/schema-registry-operator-strimzi/commit/1e6d56da0a81a28fb5750f5f6b3b66c73bf98fa5))
* **deps:** Bump sigs.k8s.io/controller-runtime from 0.24.1 to 0.25.0 ([cf6ab4a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/cf6ab4ad8b773e5385c65c6c244c2862450e1a8c))
* **deps:** Bump sigs.k8s.io/controller-runtime from 0.25.0 to 0.25.1 ([b36e738](https://github.com/Randsw/schema-registry-operator-strimzi/commit/b36e738024925009765c3d371e2cc77e0d770f72))
* **deps:** Bump sigs.k8s.io/controller-runtime from 0.25.1 to 0.25.2 ([e2d06ad](https://github.com/Randsw/schema-registry-operator-strimzi/commit/e2d06ad7f7f34759d28da80f17925a7a01881cb9))
* **docker:** improve Dockerfile for multi-arch, size and reproducibility ([c8c6de9](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c8c6de98117dc83419bddedd07608389a8cccbac))
* **docker:** keep trailing newline in .dockerignore ([e6aea5a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/e6aea5a8fdb160b1f22651921f8c952ed34cd33f))


### 🧪 Tests

* **controller:** add SASL/SCRAM auth unit and envtest coverage (Step 6) ([4c79152](https://github.com/Randsw/schema-registry-operator-strimzi/commit/4c79152274d35f42a11dc6282f15f78aed1a89d8))


### 🚀 Features

* add SASL auth support with PKCS8 cert keys and envtest e2e ([3bd3824](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3bd3824767f9421ffadb349d57676450bd304501))
* **controller:** add auth resolver and KafkaUser lookup for SASL/SCRAM (Step 2) ([7f042e7](https://github.com/Randsw/schema-registry-operator-strimzi/commit/7f042e7ea78f4b1736a6cb794b8b4516d5a23fb2))
* **controller:** branch deployment pod spec for SASL/SSL security protocols (Step 4) ([3b78449](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3b78449d4e1878ddbe52a71d4ee65f9437294271))
* **controller:** branch secret creation for SASL/SSL security protocols (Step 3) ([fcf244e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/fcf244eb4b1e4808e176ac04afdf944e1218f56a))
* **controller:** rework secret rotation for SASL/SSL modes (Step 5) ([44f54af](https://github.com/Randsw/schema-registry-operator-strimzi/commit/44f54af75d704406b2efa470e83e4eede9057ab6))
* **crd:** add SASL security protocol values to SecurityProtocol enum (Step 1) ([1638e79](https://github.com/Randsw/schema-registry-operator-strimzi/commit/1638e792c1e9bf2c404f4d352ebdceb15e22beea))

## [1.9.3](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.9.2...1.9.3) (2026-07-21)


### 🛠 Fixes

* Fix lint issue ([ac983ac](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ac983acb46ff91353e09d01440c63470e1c0cf4b))
* Improve security ([0d361e6](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0d361e611da21c17c4d9171adf5633c196225359))

## [1.9.2](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.9.1...1.9.2) (2026-07-21)


### 🛠 Fixes

* Improve code ([9dd23a5](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9dd23a5a1b4c0eedeb91aa8925ce873a3c498f80))

## [1.9.1](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.9.0...1.9.1) (2026-07-21)


### 🛠 Fixes

* fix minor bugs ([8a3ee02](https://github.com/Randsw/schema-registry-operator-strimzi/commit/8a3ee024bf02fbdadd9a8604b1c1e7f746f29e4d))

## [1.9.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.8.0...1.9.0) (2026-07-20)


### 🦊 CI/CD

* **deps:** Bump actions/setup-python from 6 to 7 ([10033bf](https://github.com/Randsw/schema-registry-operator-strimzi/commit/10033bf60a25156029e7c49d46b7d66cc3919e43))


### 🚀 Features

* **helm:** Use metav1.Conditions in Status instead of string ([535b28f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/535b28f3ab59a4460757520ab9162d893493329f))


### 🛠 Fixes

* Fix critical bugs ([63598e6](https://github.com/Randsw/schema-registry-operator-strimzi/commit/63598e6ca48e4157d9a5a8229f1ee4a23a9224ed))

## [1.8.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.7.1...1.8.0) (2026-07-18)


### 🚀 Features

* Use metav1.Conditions in Status instead of string ([126827e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/126827e165293876a35ab78d99e78a76437a2f9c))

## [1.7.1](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.7.0...1.7.1) (2026-07-18)


### 💈 Style

* Rename another var in Go style ([c43bd8a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c43bd8a435dca92e46e6ecdc8b44c10e0be68b7d))
* Rename var in Go style ([53273ee](https://github.com/Randsw/schema-registry-operator-strimzi/commit/53273ee5a9472819b549380f02cc972cd8365312))


### 🛠 Fixes

* Fix metrics var name ([19510c3](https://github.com/Randsw/schema-registry-operator-strimzi/commit/19510c31473e46c20162ae274f936204634a2687))
* Fix more typos ([37db20e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/37db20e7b86be89f745cbc5afdef06d5007defaa))
* Fix typos ([168c45b](https://github.com/Randsw/schema-registry-operator-strimzi/commit/168c45b98299ea8b1ce16701fa1333e24761fcf6))
* Remove old func ([88498e0](https://github.com/Randsw/schema-registry-operator-strimzi/commit/88498e0f74ece69b4c1da8ebeccf89038c84a0d6))

## [1.7.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.6.1...1.7.0) (2026-07-18)


### 🧪 Tests

* **certprocessor:** Improve tests ([34bc7fc](https://github.com/Randsw/schema-registry-operator-strimzi/commit/34bc7fc9cb74902932681160d4a99132c5b50316))
* **controller:** Add more tests ([a6eb87b](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a6eb87be993b03b53f4df1736f03d7a271fe3d12))
* **k8s:** Improve tests ([2b2697c](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2b2697ce76cdd60022198242e738b154275858ea))


### 🚀 Features

* Update CRD with default fields values ([907a508](https://github.com/Randsw/schema-registry-operator-strimzi/commit/907a508eb7649d0090f91a8d8766c8702b04bfbc))


### 🛠 Fixes

* Allow TLSSecretName be empty ([4ea194a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/4ea194ae7f32b508654b91cd75b5bc893ba0613a))

## [1.6.1](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.6.0...1.6.1) (2026-07-17)


### 🛠 Fixes

* Add default values to spec field ([d03fdbc](https://github.com/Randsw/schema-registry-operator-strimzi/commit/d03fdbc9281b1af0f191e53c8aadd2e2885a1d67))
* Add spec field validation ([c49e806](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c49e8060883220decfda9e472130a12c6e788aa7))

## [1.6.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.5.0...1.6.0) (2026-07-17)


### 🦊 CI/CD

* **deps:** Bump actions/setup-go from 6 to 7 ([6fafe33](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6fafe33af73c286dd26aabc25e336bf18376fe59))


### 🚀 Features

* Upgrade deployment and service after CRD spec update ([fdd7529](https://github.com/Randsw/schema-registry-operator-strimzi/commit/fdd75295ac8852fbc3991624cf9867fab9f78e5d))
* **helm-chart:** Upgrade CRD in chart ([89ff562](https://github.com/Randsw/schema-registry-operator-strimzi/commit/89ff5628ec93273ba29b9f47c55f112a13938873))


### 🛠 Fixes

* Check if annotation is nil to avoid panic ([64b15b0](https://github.com/Randsw/schema-registry-operator-strimzi/commit/64b15b06b2ff08745f5ff0e33fdf9b51e6aa3298))

## [1.5.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.4.5...1.5.0) (2026-07-17)


### 🚀 Features

* Add probes to generated deployment. Java HeapOpt now configured from CRD ([f8c26e8](https://github.com/Randsw/schema-registry-operator-strimzi/commit/f8c26e85c59d085d66dbb636f1b41a1310e0e405))


### 🛠 Fixes

* Add scheme to probe. Fix typo in json field naming ([27f54d6](https://github.com/Randsw/schema-registry-operator-strimzi/commit/27f54d69753addf431152545c88ccd79e4ddd8ed))

## [1.4.5](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.4.4...1.4.5) (2026-07-14)


### 🦊 CI/CD

* **deps:** Bump actions/setup-node from 6 to 7 ([fc49537](https://github.com/Randsw/schema-registry-operator-strimzi/commit/fc49537893023390e47fdc6036d424a09e24705f))


### 🛠 Fixes

* Use Enentually insead of sleep ([dde6934](https://github.com/Randsw/schema-registry-operator-strimzi/commit/dde6934b730988c634c00bfe8c3e81e4febfcd4b))

## [1.4.4](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.4.3...1.4.4) (2026-07-14)


### 🛠 Fixes

* Add check if jksSecret is nil ([0f8cc19](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0f8cc19ca52f0876c18d80507a54004d8c281cb7))
* Controller-runtime in-place mutate object in create function. Read secret to get resourceVersion unnessesary ([c570b5d](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c570b5d679b8008ce2317d946bebcab009424f4b))

## [1.4.3](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.4.2...1.4.3) (2026-07-14)


### 🛠 Fixes

* Add password presence check in secret ([f26f4fb](https://github.com/Randsw/schema-registry-operator-strimzi/commit/f26f4fbb8e6de2d82845f167d111b6c314cd3cec))
* Fix registry version parsing ([37e5940](https://github.com/Randsw/schema-registry-operator-strimzi/commit/37e59408c208e9cdb76c7c87390ff60d0dd3bf45))

## [1.4.2](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.4.1...1.4.2) (2026-07-13)


### 🛠 Fixes

* Return defer func for cert and key files ([c6eaab1](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c6eaab1b459e35a895bffddbbcce9b7933c9f74f))
* Use crypto/rand to generate random bytes ([8f4c797](https://github.com/Randsw/schema-registry-operator-strimzi/commit/8f4c7972d85d733bd3819cb3fe2e921e307c3639))

## [1.4.1](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.4.0...1.4.1) (2026-07-13)


### 🦊 CI/CD

* **deps:** Bump actions/checkout from 6 to 7 ([67bb637](https://github.com/Randsw/schema-registry-operator-strimzi/commit/67bb63785b2ae2eeb087284a977aa182afe519b9))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.28.2 to 2.28.3 ([73e3924](https://github.com/Randsw/schema-registry-operator-strimzi/commit/73e3924dc22627a1af3ea33c14ec212928b7d03c))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.28.3 to 2.29.0 ([2f86687](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2f8668722c93ee2abe73581b86fd23b0317ff1c7))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.29.0 to 2.30.0 ([0544e09](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0544e094b561e227420bda15c5fbc0fa461b74fe))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.30.0 to 2.31.0 ([53880aa](https://github.com/Randsw/schema-registry-operator-strimzi/commit/53880aaebb86270b8693ca94f09d7133c3c876b4))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.31.0 to 2.32.0 ([1300c13](https://github.com/Randsw/schema-registry-operator-strimzi/commit/1300c130b5b93729c2dacabefd133d9c337f0dd2))
* **deps:** Bump github.com/onsi/gomega from 1.40.0 to 1.41.0 ([564b67c](https://github.com/Randsw/schema-registry-operator-strimzi/commit/564b67caadb66b87c2f6032f4d19ebb3b8bdbfa5))
* **deps:** Bump github.com/onsi/gomega from 1.41.0 to 1.42.0 ([1c0f3d7](https://github.com/Randsw/schema-registry-operator-strimzi/commit/1c0f3d7465ec595e9a03f90c654d3de0562cf0ef))
* **deps:** Bump github.com/onsi/gomega from 1.42.0 to 1.42.1 ([4cc969d](https://github.com/Randsw/schema-registry-operator-strimzi/commit/4cc969dbd73d8843c0887a62e1bfa8864b430b64))
* **deps:** Bump github.com/scholzj/strimzi-go from 0.9.0 to 0.10.0 ([38b96dd](https://github.com/Randsw/schema-registry-operator-strimzi/commit/38b96dd491a885c405e9ae92ef758920507f1a46))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.36.0 to 0.36.1 ([edbf68a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/edbf68a785b1bf251c94a87b5f109d05149afcf6))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.36.1 to 0.36.2 ([664eda7](https://github.com/Randsw/schema-registry-operator-strimzi/commit/664eda7f5e28c9bace44efa7fbc3177d28e0399a))
* **deps:** Bump sigs.k8s.io/controller-runtime from 0.24.0 to 0.24.1 ([edf28cf](https://github.com/Randsw/schema-registry-operator-strimzi/commit/edf28cf199c124dd78147618d888e6f5a12ac185))
* **deps:** Bump ubuntu from 24.04 to 26.04 ([60fec0f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/60fec0f71f6b008def9731c0214fd35b81013138))


### 🛠 Fixes

* Register monitoring ([32e23e9](https://github.com/Randsw/schema-registry-operator-strimzi/commit/32e23e958c4e31cabd952ad4ad544e9a2e654698))

## [1.4.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.3.0...1.4.0) (2026-05-06)


### 🦊 CI/CD

* **deps:** Bump actions/checkout from 4 to 5 ([ed8ecc8](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ed8ecc819b2478f807e0673c76f7a179fa38787c))
* **deps:** Bump actions/checkout from 5 to 6 ([99d1ad5](https://github.com/Randsw/schema-registry-operator-strimzi/commit/99d1ad50b930b3c62fc9a15c06da3b1209ee059a))
* **deps:** Bump actions/setup-go from 5 to 6 ([3886f88](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3886f889112509a016aa775cdf672b18fabf5a8b))
* **deps:** Bump actions/setup-node from 4 to 5 ([7b7fda7](https://github.com/Randsw/schema-registry-operator-strimzi/commit/7b7fda719d19955a154828f0bc0feade40c2c1a4))
* **deps:** Bump actions/setup-node from 5 to 6 ([573b4cf](https://github.com/Randsw/schema-registry-operator-strimzi/commit/573b4cf70c8d2f70947d9b52e53c9d001373da90))
* **deps:** Bump actions/setup-python from 5 to 6 ([6ec4921](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6ec49211e124df0967c79dea909cd5fcd9890d8b))
* **deps:** Bump azure/setup-helm from 4 to 5 ([2094d01](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2094d01bfef0e69747a8a41f56288decb031f5ce))
* **deps:** Bump docker/build-push-action from 6 to 7 ([5771034](https://github.com/Randsw/schema-registry-operator-strimzi/commit/5771034745839da38acbff20720ab3b171ba2568))
* **deps:** Bump docker/login-action from 3 to 4 ([4c71636](https://github.com/Randsw/schema-registry-operator-strimzi/commit/4c7163676e3b9aef7546d9ccd460ddebc3952d13))
* **deps:** Bump docker/metadata-action from 5 to 6 ([a5bb3dd](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a5bb3ddb91beddb3d595e56f5ed8083fb9e0f1af))
* **deps:** Bump docker/setup-buildx-action from 3 to 4 ([6493bbc](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6493bbc83619b75b8e7e8c326d8a63c6e83b340e))
* **deps:** Bump github.com/go-logr/logr from 1.4.2 to 1.4.3 ([5f1c520](https://github.com/Randsw/schema-registry-operator-strimzi/commit/5f1c520335aa9696d6718de8e97cca4b53deca1b))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.23.4 to 2.24.0 ([0906b13](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0906b1361efc03f6ec7198d4bdf49fc6a35b90b5))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.24.0 to 2.25.0 ([b3119ab](https://github.com/Randsw/schema-registry-operator-strimzi/commit/b3119ab0fa534575c876ebbefaad2bd1c35028f8))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.25.1 to 2.25.2 ([7eac428](https://github.com/Randsw/schema-registry-operator-strimzi/commit/7eac428f0128c7d4462a06b880e467ab75ec905d))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.25.2 to 2.25.3 ([ccedc92](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ccedc92774133f81db5bc4eaf78ed1bf99cf75e4))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.25.3 to 2.26.0 ([79401a5](https://github.com/Randsw/schema-registry-operator-strimzi/commit/79401a557aaa7fec29327c77c020f327fea2cec9))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.26.0 to 2.27.1 ([ae2a0eb](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ae2a0eba4d3db78b2dd41a9828c74455a866cde5))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.27.1 to 2.27.2 ([663145d](https://github.com/Randsw/schema-registry-operator-strimzi/commit/663145d82b0b4879f367ce92bdcde4b4150de392))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.27.2 to 2.27.3 ([a6a0e1c](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a6a0e1c8c0f7ac4d5e3ff5b9104c93aa79878773))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.27.3 to 2.27.4 ([06c11c0](https://github.com/Randsw/schema-registry-operator-strimzi/commit/06c11c0aaf131d822944391c9f282a19575d934b))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.27.4 to 2.27.5 ([74de87f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/74de87f0bae745480586f1a692a67d6cc4a0abe4))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.27.5 to 2.28.1 ([dece8e7](https://github.com/Randsw/schema-registry-operator-strimzi/commit/dece8e75fc9f19ff5a22660b420541277df29ae4))
* **deps:** Bump github.com/onsi/ginkgo/v2 from 2.28.1 to 2.28.2 ([68f31f1](https://github.com/Randsw/schema-registry-operator-strimzi/commit/68f31f15337a97e4e68bc7cfc9e6e5c27015a73e))
* **deps:** Bump github.com/onsi/gomega from 1.37.0 to 1.38.0 ([52a7318](https://github.com/Randsw/schema-registry-operator-strimzi/commit/52a73182e874e59fc20690ed2e53e66d8d100ba4))
* **deps:** Bump github.com/onsi/gomega from 1.38.0 to 1.38.1 ([8fe8d1e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/8fe8d1eb58526de0919444314804dd8eb9d5133e))
* **deps:** Bump github.com/onsi/gomega from 1.38.1 to 1.38.2 ([1622670](https://github.com/Randsw/schema-registry-operator-strimzi/commit/16226708bfe89d4b6538620f1e9c3d4f8fa27d89))
* **deps:** Bump github.com/onsi/gomega from 1.38.2 to 1.38.3 ([cb0fb4f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/cb0fb4f35bdf81dcb547d0d307d4a8aa556d2144))
* **deps:** Bump github.com/onsi/gomega from 1.38.3 to 1.39.0 ([5fa914a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/5fa914aff5e00caa066083090aae3d26a08e79fa))
* **deps:** Bump github.com/onsi/gomega from 1.39.0 to 1.39.1 ([472c2f9](https://github.com/Randsw/schema-registry-operator-strimzi/commit/472c2f9cbe556ca74240171aac6bd7cc1d423561))
* **deps:** Bump github.com/onsi/gomega from 1.39.1 to 1.40.0 ([48e2e56](https://github.com/Randsw/schema-registry-operator-strimzi/commit/48e2e563b0c65887bfb99b2ecee7bb590960381a))
* **deps:** Bump github.com/prometheus/client_golang ([fd2d7ec](https://github.com/Randsw/schema-registry-operator-strimzi/commit/fd2d7ec6b2a4be013eec603ff99e1fb3fb37656e))
* **deps:** Bump github.com/prometheus/client_golang ([fb9db73](https://github.com/Randsw/schema-registry-operator-strimzi/commit/fb9db736e30607e800c50bfdde53cbd1c26938bd))
* **deps:** Bump go.uber.org/zap from 1.27.0 to 1.27.1 ([2a01d05](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2a01d05bba4cb984700fd46a8a799b46ad4c1cb1))
* **deps:** Bump go.uber.org/zap from 1.27.1 to 1.28.0 ([b7868b4](https://github.com/Randsw/schema-registry-operator-strimzi/commit/b7868b4a1b9c2249805a609c7cb0036908c309d5))
* **deps:** Bump golang from 1.24 to 1.25 ([244c439](https://github.com/Randsw/schema-registry-operator-strimzi/commit/244c4392b26cc7b3822f9a0dc24530d51cb672c3))
* **deps:** Bump golang from 1.25 to 1.26 ([1316533](https://github.com/Randsw/schema-registry-operator-strimzi/commit/13165332c24b6312b7e203d555197c7a13fad543))
* **deps:** Bump golangci/golangci-lint-action from 8 to 9 ([bef3d20](https://github.com/Randsw/schema-registry-operator-strimzi/commit/bef3d20d44bb2883a22ef749d98a577e27fa8ead))
* **deps:** Bump helm/chart-testing-action from 2.7.0 to 2.8.0 ([7080cfb](https://github.com/Randsw/schema-registry-operator-strimzi/commit/7080cfbbcdd4b306ca51797df8cc94c00fc41056))
* **deps:** Bump helm/kind-action from 1.12.0 to 1.13.0 ([3092921](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3092921906217d84be93441b7992dbbb228e5753))
* **deps:** Bump helm/kind-action from 1.13.0 to 1.14.0 ([c6d834c](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c6d834c6965242e9a1c03c583bde73f3696f093e))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.33.0 to 0.33.1 ([ce2a229](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ce2a229f095ad2deb9c5f33af9d8440801fc0b97))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.33.1 to 0.33.2 ([5da6fca](https://github.com/Randsw/schema-registry-operator-strimzi/commit/5da6fca650cc1c8fb2b84829827f85c258206d70))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.33.2 to 0.33.3 ([2d66237](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2d66237ff9745d61595fe1b57aab46817277ddaa))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.33.3 to 0.33.4 ([3b3681b](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3b3681b3dfe7109d5832dafa8783a0147a691e04))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.33.4 to 0.34.0 ([71e92d4](https://github.com/Randsw/schema-registry-operator-strimzi/commit/71e92d441a7bb9a23fe715b8910f1bf36efc9678))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.34.0 to 0.34.1 ([8ce32ab](https://github.com/Randsw/schema-registry-operator-strimzi/commit/8ce32ab143a4d75fe2f754f42beaccb6dab774ee))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.34.1 to 0.34.2 ([e96506c](https://github.com/Randsw/schema-registry-operator-strimzi/commit/e96506c90053223e49a18870ab839bb26470a572))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.34.2 to 0.34.3 ([aebc615](https://github.com/Randsw/schema-registry-operator-strimzi/commit/aebc6154dc2baeb4794bb03d400081116b347a76))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.34.3 to 0.35.0 ([47df7cf](https://github.com/Randsw/schema-registry-operator-strimzi/commit/47df7cf411df4b3126d947783c97c66bf22268e8))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.35.0 to 0.35.1 ([3e58e65](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3e58e6513f9fec35dccef9e3c2bbf9c936e373d1))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.35.1 to 0.35.2 ([cc8b0de](https://github.com/Randsw/schema-registry-operator-strimzi/commit/cc8b0de11008f0783e5a8e61361006cdae705b01))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.35.2 to 0.35.3 ([496d7a0](https://github.com/Randsw/schema-registry-operator-strimzi/commit/496d7a07ac013547a5d7b76cd0c40f9239b158d4))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.35.3 to 0.35.4 ([6237fdd](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6237fdd85418de8f019b3a5b1c3f99fa7d2248df))
* **deps:** Bump sigs.k8s.io/controller-runtime from 0.20.4 to 0.21.0 ([d4f1370](https://github.com/Randsw/schema-registry-operator-strimzi/commit/d4f13702469ae18fe2f76c7d207c8640af440eac))
* **deps:** Bump sigs.k8s.io/controller-runtime from 0.21.0 to 0.22.0 ([a52f445](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a52f4457a73d79c71450d7af0ac81d5987d55761))
* **deps:** Bump sigs.k8s.io/controller-runtime from 0.22.0 to 0.22.1 ([18f8a3d](https://github.com/Randsw/schema-registry-operator-strimzi/commit/18f8a3d701b2c8ef6c3a1a489dd6c5af71cbf212))
* **deps:** Bump sigs.k8s.io/controller-runtime from 0.22.1 to 0.22.2 ([28dc257](https://github.com/Randsw/schema-registry-operator-strimzi/commit/28dc2571d829570cbb7491556ac9c484d37d9721))
* **deps:** Bump sigs.k8s.io/controller-runtime from 0.22.2 to 0.22.3 ([8bbbab5](https://github.com/Randsw/schema-registry-operator-strimzi/commit/8bbbab556662c2fffb44e81ef3649531b8be35ad))
* **deps:** Bump sigs.k8s.io/controller-runtime from 0.22.3 to 0.22.4 ([822c138](https://github.com/Randsw/schema-registry-operator-strimzi/commit/822c138212df2bfe03f966943382fa296f35ef0a))
* **deps:** Bump sigs.k8s.io/controller-runtime from 0.22.4 to 0.23.0 ([e713782](https://github.com/Randsw/schema-registry-operator-strimzi/commit/e713782335cdbcb497733eb80803c954b91d8962))
* **deps:** Bump sigs.k8s.io/controller-runtime from 0.23.0 to 0.23.1 ([872461d](https://github.com/Randsw/schema-registry-operator-strimzi/commit/872461d935be9a21ff13706d604ac1a794589f3b))
* **deps:** Bump sigs.k8s.io/controller-runtime from 0.23.1 to 0.23.2 ([2029924](https://github.com/Randsw/schema-registry-operator-strimzi/commit/20299247c0b2634edebf679a64b92e3ac55061b6))
* **deps:** Bump sigs.k8s.io/controller-runtime from 0.23.2 to 0.23.3 ([6135ce5](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6135ce5c3e5ce5374e7b63b3d9bcb0ee1f5b2cde))
* **deps:** Bump softprops/action-gh-release from 2 to 3 ([9e5c396](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9e5c396318c47d47e6a33e1bba3e717f4f377c9a))
* **deps:** Bump tj-actions/changed-files from 46 to 47 ([3a13289](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3a13289afc7e2891f28de87d06837c01aa8f8118))
* **helm:** Add emptydir volume to operator deployment ([1aac4e7](https://github.com/Randsw/schema-registry-operator-strimzi/commit/1aac4e7c4752be12ed784fc444e9c861a174f29e))


### 🚀 Features

* **controller-gen:** Remove deprecated scheme.Builder ([ea81a55](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ea81a5599b8517646e358ed0020089692ec33217))


### 🛠 Fixes

* **strimzi-kafka:** Update strimzi kafka api spec to v1 ([01a028d](https://github.com/Randsw/schema-registry-operator-strimzi/commit/01a028dac078925f050a2e424cd757003dbbef68))


### Other

* Bump controller-toll version to 0.16.5 ([841b303](https://github.com/Randsw/schema-registry-operator-strimzi/commit/841b303ee5266cc9438833f8219382dd8e8489e6))
* **deps:** Bump golang to 1.26 ([90a0989](https://github.com/Randsw/schema-registry-operator-strimzi/commit/90a0989be93b685a2cf7f2a52da65d0e9f8901b9))
* **deps:** Bump golang version to 1.25 ([8a2fa81](https://github.com/Randsw/schema-registry-operator-strimzi/commit/8a2fa81b60beac9f3197f99caea2432591379de2))

## [1.3.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.2.0...1.3.0) (2025-05-06)


### :scissors: Refactor

* Rename key password in TLS secret ([4a5c72c](https://github.com/Randsw/schema-registry-operator-strimzi/commit/4a5c72c07ab56a127b4edee79a19de69a27cef3b))


### 🦊 CI/CD

* **deps:** Bump golangci/golangci-lint-action from 7 to 8 ([a1d33e6](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a1d33e67351b1b1b86cddc965073146e177ff1f6))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.32.4 to 0.33.0 ([9e27b55](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9e27b55cd5b0035176db3b2f2ef8e0f1346d24e7))


### 🧪 Tests

* Add test - Renew TLS secret after kafka cluster CA is updated ([360141f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/360141ff26c260976e284c3cea8928e89e9a47e7))


### 🚀 Features

* Add status field to CRD. Set to Ok if schema registry pod is running. Not ready otherwise ([1e98728](https://github.com/Randsw/schema-registry-operator-strimzi/commit/1e9872823c1f145c2019fa3b4570a7c280530329))


### 🛠 Fixes

* Print status in get request ([3e2cd81](https://github.com/Randsw/schema-registry-operator-strimzi/commit/3e2cd8111b60b3bb75f21b3bcf06b2b2cd7bcf3d))


### Other

* **deps:** Bump golang version ([68b2727](https://github.com/Randsw/schema-registry-operator-strimzi/commit/68b2727a98a422329cc57e7afeb0cba9724ef40d))

## [1.2.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.1.4...1.2.0) (2025-04-24)


### 🚀 Features

* Renew REST API TLS secret if cluster CA cert is changed ([a90bff4](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a90bff437af2f905818ca7762366680dad3a3bef))

## [1.1.4](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.1.3...1.1.4) (2025-04-23)


### :scissors: Refactor

* Move all CRUD kubernetes resource operation in separate file ([38bc187](https://github.com/Randsw/schema-registry-operator-strimzi/commit/38bc1879d5d806fd58bdc49f8b55a493fe588663))
* Refactor certProccessor ([2215823](https://github.com/Randsw/schema-registry-operator-strimzi/commit/22158233d62d5c11ad1ddda10535954e6f8ea3db))
* Refactor some function ([fbd05d8](https://github.com/Randsw/schema-registry-operator-strimzi/commit/fbd05d8125a597b4b0ac3faf76431bc1342585e7))
* Refactoring the Reconcile function ([48bbec7](https://github.com/Randsw/schema-registry-operator-strimzi/commit/48bbec7b239f80819946deac185b8b8f38b8731c))


### 🦊 CI/CD

* **deps:** Bump k8s.io/apiextensions-apiserver from 0.32.3 to 0.32.4 ([794ac8e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/794ac8ef2bd5e133f05602687a1d6948b47fc97f))


### 🧪 Tests

* Add test to check if JKS secret is updated after update on Cluster CA ca cert secret or User secret ([62a2b9a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/62a2b9a5f519e5d6d63edcb0395776622034cacc))


### 🛠 Fixes

* Add verbosity level to logs ([ac58e51](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ac58e51317302d1af5792b7def17a920fc532e47))
* Move some message to debug level. Expand logger config ([9ced352](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9ced3523439d9f4123d2bee13369ae02b7e0751a))
* Remove level colorization in logger ([b857211](https://github.com/Randsw/schema-registry-operator-strimzi/commit/b857211f40210f01c0d1ff45e0a0b44db70fc481))
* Set default level to info. Add more fields to log message ([936c412](https://github.com/Randsw/schema-registry-operator-strimzi/commit/936c4123d8d3b907f78982903881b050310ac810))

## [1.1.3](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.1.2...1.1.3) (2025-04-17)


### 🛠 Fixes

* Add timeout after write secret and before read. Add return block if error is occured ([6d982eb](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6d982ebe6301b58259a1c1d9a5c77a6d08f075ac))
* Improve log message ([0aee7ea](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0aee7eabb7b706ed6dffa274a80c2e938e8282e8))
* Remove logs from setupManager. Add logs about secret creation success. ([ab228a1](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ab228a1ae93c220aac7cf1797f697ba8cc5f7749))

## [1.1.2](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.1.1...1.1.2) (2025-04-17)


### 📔 Docs

* Add badges ([f0e8e5c](https://github.com/Randsw/schema-registry-operator-strimzi/commit/f0e8e5c485a3aa58a95d97f37a1762394aa026e2))
* Add description of TLS secret format ([817f09e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/817f09e7ffd39da52747c00ec377cd7f58587d60))
* Fix badges url ([c624063](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c6240637b63536888f6193e6e82f1c56b9bd5d33))
* Update header ([7b559cd](https://github.com/Randsw/schema-registry-operator-strimzi/commit/7b559cd086b8cf0c034fa4c76ad62daa21b33f2e))


### 🦊 CI/CD

* Fix chart release conditions ([675d49d](https://github.com/Randsw/schema-registry-operator-strimzi/commit/675d49d117a5f9c7afa09b996db11914a94c147d))
* Trigger action when tpl file is changed ([c7f0924](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c7f0924a7f1db510053e9fec6f652818efae0bcc))


### 🧪 Tests

* Fix linter error ([0ce45e8](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0ce45e8c45556e61c56e59164c4b104bece3bca3))


### 🛠 Fixes

* Update CRD in helm chart ([05f6fff](https://github.com/Randsw/schema-registry-operator-strimzi/commit/05f6fff076290e627418c5a45391a979e3893d03))

## [1.1.1](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.1.0...1.1.1) (2025-04-16)


### 📔 Docs

* add overview and motivation part ([bc93a9e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/bc93a9e0fe5d39e03065d36b632032167b4fa7e5))
* Finish documentation ([33aff41](https://github.com/Randsw/schema-registry-operator-strimzi/commit/33aff414e8485f1965420adb25184d6493a2bacd))
* Start motivation part ([5fac66a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/5fac66a573ad1145d754955fd786094ec372bd9e))


### 🛠 Fixes

* Remove unsued CRD field ([4c9b35f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/4c9b35f106cbcbd67967f3183fa9b95679efa30f))

## [1.1.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.0.3...1.1.0) (2025-04-15)


### 🦊 CI/CD

* **deps:** Bump golang from 1.23 to 1.24 ([6f7fbe8](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6f7fbe8f4f45a341f5fa1b50002bd388d0c17b53))
* **deps:** Bump k8s.io/apiextensions-apiserver from 0.32.1 to 0.32.3 ([448ca19](https://github.com/Randsw/schema-registry-operator-strimzi/commit/448ca19131a15bb4fef36b86fe095dbe53ff0ba7))
* Build commit not trigger release ([bca60a9](https://github.com/Randsw/schema-registry-operator-strimzi/commit/bca60a9931848c44d709865d636c149289454d78))
* Use go 1.24 in github actions ([962b57e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/962b57e32c3381b3a94f83a7fc51732941dafe68))


### 🚀 Features

* Generate keyystore for schema registry TLS ([5150c93](https://github.com/Randsw/schema-registry-operator-strimzi/commit/5150c93c962c9057cdd7383540e1de6a322524dd))
* TLS secret create for schema-registry ([b61d1a3](https://github.com/Randsw/schema-registry-operator-strimzi/commit/b61d1a306e474ad40c2c68570b4615c8a198a039))


### 🛠 Fixes

* Add file close ([4047667](https://github.com/Randsw/schema-registry-operator-strimzi/commit/40476674c37efc35cba283d0516c82b6ee6cde70))
* Add service name without namespace to TLS cert SAN ([71055cf](https://github.com/Randsw/schema-registry-operator-strimzi/commit/71055cfbebf095fd73b5c410309fbeafafef8434))
* Check if secret not null before creation. Fix service ([c94a354](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c94a35413ca9adfb9d49c978cffa5b30f73288d4))


### Other

* Update package ([c32a3bd](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c32a3bdedf8348d8b358b6be8e0bc35a95ddc374))

## [1.0.3](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.0.2...1.0.3) (2025-04-14)


### 🦊 CI/CD

* **deps:** Bump github.com/onsi/gomega from 1.36.1 to 1.37.0 ([0ba99ab](https://github.com/Randsw/schema-registry-operator-strimzi/commit/0ba99ab28fc9f14c9e0cf1cbfa4d0cdba43ec51b))


### Other

* **deps:** bump github.com/onsi/ginkgo/v2 from 2.22.0 to 2.23.4 ([f8e92cc](https://github.com/Randsw/schema-registry-operator-strimzi/commit/f8e92cc4f638b4d046358ed418844ac65914c833))
* **deps:** bump github.com/prometheus/client_golang ([50f640d](https://github.com/Randsw/schema-registry-operator-strimzi/commit/50f640d915aac962f9b345fbd617ce47e3046273))

## [1.0.2](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.0.1...1.0.2) (2025-04-14)


### 🦊 CI/CD

* Check actor ([256ca27](https://github.com/Randsw/schema-registry-operator-strimzi/commit/256ca2753d9c995c73dc8627d25e4a9c31f47154))
* Rewrite if expression ([302056a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/302056af0001663b9ab3a143e1e6973017b4be97))
* Skip test deploy if dependabot ([2afb017](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2afb01708d810b48535cb00609b5fe03c51b8853))


### 🛠 Fixes

* remove option in secret listing ([24f965f](https://github.com/Randsw/schema-registry-operator-strimzi/commit/24f965f0bbff9d609dc795a160f15d84ece3fac5))
* Rewrite code for secret change ([762e592](https://github.com/Randsw/schema-registry-operator-strimzi/commit/762e592e630cfeb7133149a2fcad6650838903c1))

## [1.0.1](https://github.com/Randsw/schema-registry-operator-strimzi/compare/1.0.0...1.0.1) (2025-04-05)


### 📔 Docs

* Add TODO's ([b91be51](https://github.com/Randsw/schema-registry-operator-strimzi/commit/b91be51e7e410dc32f233135afcba953bc43cbec))


### 🦊 CI/CD

* Build and push test image with SHA tag ([4b11601](https://github.com/Randsw/schema-registry-operator-strimzi/commit/4b11601da8abe49e25089d3092ac6db7ce2f8a1f))
* Fix error while release if develop branch not exist ([080c05b](https://github.com/Randsw/schema-registry-operator-strimzi/commit/080c05b009a07ed753cc32c574526307fcbe7104))
* Fix helm linter config ([a55c713](https://github.com/Randsw/schema-registry-operator-strimzi/commit/a55c713577c583168d78d49293446e32bbbe0d60))
* Fix helm linter errors ([ce86705](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ce867057ca029c8da16526bff003f8660b486942))
* Testing helm linter action ([223bd79](https://github.com/Randsw/schema-registry-operator-strimzi/commit/223bd7982e7f58ea10d803f8049ab23fce5bca54))
* Use test for tag ([55d8f0c](https://github.com/Randsw/schema-registry-operator-strimzi/commit/55d8f0c9470e2767b75df93af21b0a7e53a7501c))


### 🛠 Fixes

* Add kafka scheme to controller ([eeed848](https://github.com/Randsw/schema-registry-operator-strimzi/commit/eeed848c22043b2497b827ef0992db3d59e339c1))
* Reconcile start only if secret is updated ([6ec6f5e](https://github.com/Randsw/schema-registry-operator-strimzi/commit/6ec6f5ea6f667f9af1953645de6fbb16256756d2))
* Rename label function ([9b614a4](https://github.com/Randsw/schema-registry-operator-strimzi/commit/9b614a4234594b7187617b7b7f4594b1f9fd80d3))

## [1.0.0](https://github.com/Randsw/schema-registry-operator-strimzi/compare/...1.0.0) (2025-04-02)


### 🦊 CI/CD

* Add pre-commit config ([f3aee0a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/f3aee0af3c67e262371c0c50a8042085aecf464a))
* Fix branch regexp in GH action ([1890654](https://github.com/Randsw/schema-registry-operator-strimzi/commit/1890654f7c2df44c04fe8aa886c449da6995a8df))


### 🚀 Features

* Add create truststore function ([95c2017](https://github.com/Randsw/schema-registry-operator-strimzi/commit/95c201718141877a1abffb80ffcff3f6dc57f520))
* Add GH action to build image ([2ee632a](https://github.com/Randsw/schema-registry-operator-strimzi/commit/2ee632a0566790517f858cc589f2bdcf9c3f83cb))
* Add Truststore and Keystore creation. Add tests ([83284f0](https://github.com/Randsw/schema-registry-operator-strimzi/commit/83284f0f08babd6e4e48351e7154a21daad689f6))
* **test:** Add test to password generator ([ac18634](https://github.com/Randsw/schema-registry-operator-strimzi/commit/ac18634549d1455e321475e04e02e3e0b447e067))


### 🛠 Fixes

* Fix linter errors ([4d86543](https://github.com/Randsw/schema-registry-operator-strimzi/commit/4d865439429d03c84f1c2ea7061836bc3e2deb4e))
* Fix more linter errors ([c913506](https://github.com/Randsw/schema-registry-operator-strimzi/commit/c9135067239982095a69087bfdd9ccb456c4a789))
