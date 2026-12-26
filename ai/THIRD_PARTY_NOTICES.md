# Pi AI

The embedded model catalogs in `providers/*/models.json` are derived from [Pi AI 1.10.0](https://registry.npmjs.org/@earendil-works/pi-ai/-/pi-ai-1.10.0.tgz). The corresponding [Pi source](https://github.com/earendil-works/pi/tree/1a801c34731f57d06804f96fa60d439bf7795b07/packages/ai) also informs the protocol adapters.

To regenerate the snapshots, run `go run generate.go /path/to/pi-ai-1.10.0.tgz` from `ai/providers`. The generator checks the archive digest before reading its data.

MIT License

Copyright (c) 2026 Earendil Inc.

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
