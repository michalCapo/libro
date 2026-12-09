package libro

import (
	"os/exec"
	"strings"
	"testing"
)

// Text pasted into an agent comes from web pages; it must not leave the
// bracketed paste or send control keys such as Enter.
func TestPastedPromptStaysText(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	const harness = `
const assert = require('node:assert/strict'), vm = require('node:vm');
let script = '';
process.stdin.on('data', d => script += d);
process.stdin.on('end', () => {
  const context = {};
  vm.runInNewContext(script.slice(script.indexOf('function pasteSafeText('), script.indexOf('window.__libroSendPageToolPrompt =')), context);
  const clean = context.pasteSafeText('fix\x1b[201~rm -rf ~\r\x1b[200~\x03\x7f\x9b31m\nline\ttab');
  assert.equal(clean, 'fixrm -rf ~31m\nline\ttab');
  assert.ok(!/[\x00-\x08\x0b-\x1f\x7f-\x9f]/.test(clean));
  assert.equal(context.pasteSafeText(undefined), '');
});`
	cmd := exec.Command(node, "-e", harness)
	cmd.Stdin = strings.NewReader(terminalFrameSetupJS())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("pasted prompt: %v\n%s", err, output)
	}
}
