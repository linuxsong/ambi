@echo off
rem Test agent of the Windows VM of scripts/windows/vm-test.sh; runs at
rem every logon. It looks for the job disk (a drive with \ambi-job\run.cmd
rem and no result yet), runs the job, writes result.log and exit-code.txt
rem next to it and powers off. Without a job disk it does nothing, so the
rem image can still be booted by hand.
setlocal
for /l %%i in (1,1,60) do (
  for %%d in (D E F G H I J K L M N O P Q R S T U V W X Y Z) do (
    if exist %%d:\ambi-job\run.cmd if not exist %%d:\ambi-job\exit-code.txt (
      set "job=%%d:\ambi-job"
      goto run
    )
  )
  ping -n 2 127.0.0.1 >nul
)
exit /b 0

:run
cd /d "%job%"
call run.cmd >result.log 2>&1
>exit-code.txt echo %errorlevel%
shutdown /s /t 0 /f
