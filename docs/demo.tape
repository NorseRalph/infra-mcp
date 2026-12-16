# Records docs/demo.gif. Re-record from the repo root with: vhs docs/demo.tape
# Needs: the kind cluster, `make demo-up`, and infra-mcp registered in Claude Code.
Output docs/demo.gif

Set Shell bash
Set FontSize 16
Set Width 1200
Set Height 640
Set Padding 20
Set TypingSpeed 40ms
Set Theme "Catppuccin Mocha"

Hide
Type 'export PS1="$ "' Enter
Type "clear" Enter
Show

Type "kubectl --context kind-infra-mcp -n demo get pods" Sleep 500ms Enter
Sleep 3s

Type 'claude -p "Which pods are unhealthy in the demo namespace and why? Be brief." --allowedTools mcp__infra-mcp__k8s_unhealthy_pods' Sleep 500ms Enter
Wait@120s /\$$/
Sleep 6s
