package libro

import (
	"os/exec"
	"strings"
	"testing"
)

// A flood of terminal output must reach xterm in order, a window at a time,
// and the waiting output must stay bounded.
func TestTerminalOutputQueueIsBounded(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	const harness = `
const assert = require('node:assert/strict'), vm = require('node:vm');
let script = '';
process.stdin.on('data', d => script += d);
process.stdin.on('end', () => {
  const context = {window: {}};
  vm.runInNewContext(script.slice(script.indexOf('function writeTerminalBytes('), script.indexOf('function sendTerminalInput(')), context);
  const writes = [], callbacks = [];
  const controller = {closed: false, output: {items: [], bytes: 0, writing: 0}, term: {write(data, done) { writes.push(data); callbacks.push(done); }}};
  const chunk = 'x'.repeat(64 * 1024);
  let ready = false;
  for (let i = 0; i < 200; i++) context.queueTerminalOutput(controller, chunk);
  context.queueTerminalOutput(controller, '', () => { ready = true; });
  // Xterm holds at most one window until it reports what it parsed.
  assert.equal(writes.length, context.terminalWriteWindow / chunk.length);
  assert.ok(controller.output.bytes <= context.terminalQueueLimit);
  while (callbacks.length) callbacks.shift()();
  assert.ok(ready, 'the ready callback never ran');
  assert.ok(writes.length < 200, 'output past the limit was kept');
  assert.equal(controller.output.items.length, 0);
  assert.equal(controller.output.writing, 0);
  // Binary output skips the frame marker byte.
  context.queueTerminalOutput(controller, new Uint8Array([0, 65, 66]));
  assert.deepEqual([...writes.at(-1)], [65, 66]);
});`
	cmd := exec.Command(node, "-e", harness)
	cmd.Stdin = strings.NewReader(terminalFrameSetupJS())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("terminal output queue: %v\n%s", err, output)
	}
}
