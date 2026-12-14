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
rem No network: skip the network and privacy pages of the first logon.
reg add "HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\OOBE" /v BypassNRO /t REG_DWORD /d 1 /f
reg add "HKLM\SOFTWARE\Policies\Microsoft\Windows\OOBE" /v DisablePrivacyExperience /t REG_DWORD /d 1 /f
rem Standard local user for the cross-account AF_UNIX probe (D1330).
rem Keep the test credentials in sync with vm-test.sh.
net user ambi-probe SocketVM-2026 /add
exit /b %errorlevel%
