# Clients responsive preview

Base: RC8 + subscription asset fix 08c22246b67ec295eb8552af5bffd27e40283667. Do not merge or promote without owner approval. Main's source history differs from RC8; reconcile the installer-only commits and source when merging. Preview uses same database/service paths; install only on a test server. Before release, run full regressions and browser tests at 320, 390, 768, 1024, 1280, 1920 and 2560 CSS pixels; test RTL, light/dark, account/member operations and reseller scope. Preview workflow and preview version need review before promotion.

Install after preview asset publication:

```bash
curl -fsSL https://raw.githubusercontent.com/smorad3363/vpn-ui/refs/heads/preview/clients-responsive/deploy.sh | sudo env VPNUI_RELEASE=v1.10.0-rc.8-ui.3 bash
```

UI.3 removes duplicate account menu actions and suppresses only redundant single-membership TCP downloads. Multi-membership downloads remain available.
