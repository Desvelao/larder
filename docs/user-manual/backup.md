# Backup

The first screen. It shows the connected drive, the selected plan and its steps,
the last successful backup and recent runs.

## What the drive card says

| Message | What to do |
| --- | --- |
| No drive connected | Plug in a drive the plan names. The page updates by itself |
| Backup drive ready | You can start |
| Backup blocked: unknown drive | The drive is not trusted. Nothing was written to it. [Trust it](trusted-devices.md), or eject it |
| This drive is not in the plan | Choose another plan, or add the drive's name to this one |
| Safe to unplug | The drive was ejected |

## Run a backup

1. Plug in the drive.
2. Choose the **Plan to run**.
3. Read the summary: files to add and to update, and old dumps to delete.
   **Preview changes** lists them (up to 500 files per step). **Check again**
   recalculates.
4. Choose **Back up to USB**.
5. When it finishes, choose **Safely eject**. Unplug only after "Safe to unplug".

The button is unavailable when the plan is invalid, the drive is locked,
read-only or reporting an error, there is not enough space, or a restore or
restore test is running.

## While it runs

The screen shows progress, the current file, each step and a live log. You can
close the page; the backup continues on the server. Keep the drive plugged in.

**Stop backup** ends the run. Files already copied are kept. Containers or
maintenance mode that the plan paused are put back.

## Results

| Result | Meaning |
| --- | --- |
| Completed | Every step succeeded |
| Failed | A step failed, there was not enough space, or something else went wrong. Read the message and the log |
| Stopped | Someone stopped it |
| Interrupted | It was cut short, for example by unplugging the drive |

