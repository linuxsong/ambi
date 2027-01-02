@echo off
rem Prepares the Windows test image of scripts/windows/vm-test.sh. The
rem unattended install (autounattend.xml) runs it once, as SYSTEM, in the
rem specialize pass, from the answer ISO.
mkdir C:\ambi
copy /y "%~dp0vm-agent.cmd" C:\ambi\vm-agent.cmd
rem The account logs on automatically and every logon starts the agent.
reg add "HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Run" /v AmbiAgent /t REG_SZ /d "C:\ambi\vm-agent.cmd" /f
rem Power off fully and never sleep: every run boots the same state.
powercfg /hibernate off
powercfg /change standby-timeout-ac 0
powercfg /change monitor-timeout-ac 0
rem A crashing test must not wait on an error dialog.
reg add "HKLM\SOFTWARE\Microsoft\Windows\Windows Error Reporting" /v DontShowUI /t REG_DWORD /d 1 /f
rem Suppress system toast notification banners (ShellExperienceHost) so they
rem never steal foreground focus during automated GUI runs.
set setup_rc=0
reg add "HKLM\SOFTWARE\Policies\Microsoft\Windows\CurrentVersion\PushNotifications" /v NoToastApplicationNotification /t REG_DWORD /d 1 /f || set setup_rc=1
reg add "HKLM\SOFTWARE\Policies\Microsoft\Windows\CurrentVersion\PushNotifications" /v NoToastApplicationNotificationOnLockScreen /t REG_DWORD /d 1 /f || set setup_rc=1
reg add "HKLM\SOFTWARE\Policies\Microsoft\Windows\CurrentVersion\PushNotifications" /v NoCloudApplicationNotification /t REG_DWORD /d 1 /f || set setup_rc=1
reg load "HKU\AmbiDefault" "C:\Users\Default\NTUSER.DAT"
if errorlevel 1 (
  set setup_rc=1
) else (
  reg add "HKU\AmbiDefault\Software\Microsoft\Windows\CurrentVersion\PushNotifications" /v ToastEnabled /t REG_DWORD /d 0 /f || set setup_rc=1
  reg add "HKU\AmbiDefault\Software\Microsoft\Windows\CurrentVersion\Notifications\Settings" /v NOC_GLOBAL_SETTING_TOASTS_ENABLED /t REG_DWORD /d 0 /f || set setup_rc=1
  reg add "HKU\AmbiDefault\Software\Microsoft\Windows\CurrentVersion\Notifications\Settings" /v NOC_GLOBAL_SETTING_ALLOW_TOASTS_ABOVE_LOCK /t REG_DWORD /d 0 /f || set setup_rc=1
  reg add "HKU\AmbiDefault\Software\Microsoft\Windows\CurrentVersion\Notifications\Settings" /v NOC_GLOBAL_SETTING_ALLOW_CRITICAL_TOASTS_ABOVE_LOCK /t REG_DWORD /d 0 /f || set setup_rc=1
  reg add "HKU\AmbiDefault\Software\Microsoft\Windows\CurrentVersion\Notifications\Settings\Windows.ActionCenter.SmartOptOut" /v Enabled /t REG_DWORD /d 0 /f || set setup_rc=1
  reg add "HKU\AmbiDefault\Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager" /v SubscribedContent-338389Enabled /t REG_DWORD /d 0 /f || set setup_rc=1
  reg unload "HKU\AmbiDefault" || set setup_rc=1
)
rem No network: skip the network and privacy pages of the first logon.
reg add "HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\OOBE" /v BypassNRO /t REG_DWORD /d 1 /f
reg add "HKLM\SOFTWARE\Policies\Microsoft\Windows\OOBE" /v DisablePrivacyExperience /t REG_DWORD /d 1 /f
rem Standard local user for the cross-account AF_UNIX probe (D1330).
rem Keep the test credentials in sync with vm-test.sh.
net user ambi-probe SocketVM-2026 /add
if errorlevel 1 exit /b %errorlevel%
exit /b %setup_rc%
