package service

import "testing"

func TestTelegramSendOnlyMode(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"", false},
		{"false", false},
		{"true", true},
		{"1", true},
		{"0", false},
		{" true ", true},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv("VPNUI_TELEGRAM_SEND_ONLY", tc.value)
			if got := telegramSendOnly(); got != tc.want {
				t.Fatalf("telegramSendOnly() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTelegramSendOnlyKeepsOutboundTransportReady(t *testing.T) {
	tgBotMutex.Lock()
	oldReady, oldRunning := botReady, isRunning
	botReady, isRunning = true, false
	tgBotMutex.Unlock()
	defer func() {
		tgBotMutex.Lock()
		botReady, isRunning = oldReady, oldRunning
		tgBotMutex.Unlock()
	}()

	t.Setenv("VPNUI_TELEGRAM_SEND_ONLY", "true")
	service := &Tgbot{}
	if !service.IsRunning() {
		t.Fatal("send-only mode must keep outbound notifications available")
	}
	service.OnReceive()
	tgBotMutex.Lock()
	receiving := isRunning
	tgBotMutex.Unlock()
	if receiving {
		t.Fatal("send-only mode must not start a polling receiver")
	}
}
