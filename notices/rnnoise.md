# RNNoise microphone filter

Harmony serves the unmodified `dist/rnnoise.wasm` from [@shiguredo/rnnoise-wasm 2022.2.0](https://www.npmjs.com/package/@shiguredo/rnnoise-wasm/v/2022.2.0) as `web/rnnoise.wasm`. The [package documentation](https://github.com/shiguredo/rnnoise-wasm/tree/2022.2.0) identifies [Shiguredo's fork](https://github.com/shiguredo/rnnoise) of [Xiph RNNoise](https://github.com/xiph/rnnoise) as the source of the compiled module. Harmony's adapter and audio worklet live in `web/noise.js` and `web/rnnoise-worklet.js`.

The distributed module is 152,656 bytes. Its SHA-256 digest is `8b60a2ab88fdae2d1a9f940249d0eb072f28ba8e796f7304347b4e07839c8853`.

The [upstream package archive](https://registry.npmjs.org/@shiguredo/rnnoise-wasm/-/rnnoise-wasm-2022.2.0.tgz) has the npm integrity value `sha512-WqkBxuqc0WhG1eQW+tKw9asclkysEb9hrbyUieBNiYQnNM9EzNXbNN5o++SwKWou/rsH4LW6LZMe+TpQQtDntg==`.

The [RNNoise BSD license](rnnoise-bsd.txt) covers RNNoise in the compiled module. The [Apache 2.0 license](rnnoise-wasm-apache.txt) covers the upstream wrapper package. The [notice served at `/rnnoise-license.txt`](rnnoise-license.txt) includes both licenses and MIT notices for [Emscripten](https://github.com/emscripten-core/emscripten/blob/main/LICENSE) and [musl libc](https://github.com/emscripten-core/emscripten/blob/main/system/lib/libc/musl/COPYRIGHT) runtime components.

Building the server requires no npm download. The browser verifies the local module's size and digest before compiling it.
