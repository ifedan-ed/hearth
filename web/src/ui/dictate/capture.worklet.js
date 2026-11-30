// Dictate's microphone tap (web/src/ui/dictate/engine.ts loads it): runs
// on the audio thread and hands the page the microphone's samples in
// blocks of about 20 ms, few enough messages to cost nothing and small
// enough that the end of speech is seen at once. Plain JavaScript: it is
// loaded as its own module by audioWorklet.addModule, outside the bundle.
class HearthCapture extends AudioWorkletProcessor {
  constructor() {
    super()
    // About 20 ms at 48 kHz.
    this.block = new Float32Array(960)
    this.n = 0
  }

  process(inputs) {
    const channel = inputs[0] && inputs[0][0]
    if (channel) {
      for (let i = 0; i < channel.length; i++) {
        this.block[this.n++] = channel[i]
        if (this.n === this.block.length) {
          this.port.postMessage(this.block, [this.block.buffer])
          this.block = new Float32Array(960)
          this.n = 0
        }
      }
    }
    // Keep running until the page disconnects the node.
    return true
  }
}

registerProcessor('hearth-capture', HearthCapture)
