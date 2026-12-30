# Local Windows FXC pair

From the repository root, run this in a standard Windows x64 PowerShell 7.4+ account with a prepared, saved VirtualBox guest.

```powershell
pwsh -NoProfile -File .\test\virtualbox-fxc\run.ps1 -Config C:\ChickenLab\Local-FXC.json
```

Append `-Check` to test the VM, isolation probes, idle capacity, private channel, per-run identity exchange and cancellation without starting the worker, requesting UAC or dispatching a build. Use a fresh shell with no CI variables. Keep the laptop awake and close other VirtualBox guests. Allow a few minutes for VM restoration and saving.

For a real run, approve the UAC prompt for Windows PowerShell. Only the scoped firewall helper runs elevated. Its rule admits TCP from the pinned guest address to the approved Chicken executable on port 7443 of the pinned worker address through the specified VirtualBox host-only adapter. It checks the process identity, SHA-256, adapter and listening endpoint. It removes its uniquely named rule when the agent exits or after 15 minutes. Existing firewall policy stays in place. Declining the prompt cancels the run.

Success requires the original [two-machine test](../../docs/windows.md#test-two-windows-machines) to pass. The initiator must deny direct NUL access under Strict LPAC. A single approved signed FXC invocation processes two inputs and returns two verified outputs. CMake and linking stay in the VM. Chicken's network brokers use mutual TLS. Both execution sandboxes stay offline. The host compares a run-specific response against both persistent ledgers and reports success only after cleanup. No Actions runner, package download or rebuild is involved.

## One-time enrollment

This harness targets a dedicated, owner-controlled lab pair. It does not configure arbitrary Windows machines, install toolchains or accept commands from the guest. Keep the staging area, saved state and configuration private and outside the checkout. Use a reviewed checkout for the launcher.

1. Complete [both Windows installations](../../docs/windows.md#test-two-windows-machines) at the same revision, through SDK registration and role verification. Use initialized, dedicated profiles. Both need an existing `chicken\spent` ledger and the original policy of Strict mode, one slot, 500m CPU, 768 MiB, 45 seconds, 10,000 credits and `allow_busy=false`. Never reset the ledgers to run the test.
2. Arrange the host staging directory with `source\bin\chicken.exe`, `worker\chicken` (the dedicated host profile) and `worker\cache`. Build the helper on Windows x64 with `go build -trimpath -buildvcs=false -o C:\ChickenLab\fxc-identity.exe ./test/virtualbox-fxc/identity`. Use a private, non-inheriting directory at `%LOCALAPPDATA%\Chicken\VMs\<vm-uuid>` with inheritable full control for only the current user and SYSTEM for ephemeral host files.
3. In the enrolled standard guest account, stage the same CLI and the exact `go test -c ./cmd/chicken` test executable at `%LOCALAPPDATA%\ChickenPair\bin\chicken.exe` and `bin\fxc-pair.test.exe`. Create `cmd\chicken` and copy the original `test\windows-fxc-nul.cmake` into `test`, both relative to `ChickenPair`. Use a dedicated test profile, no CI variables, and its own initialized SDK under `%APPDATA%\chicken`.
4. Prepare a Windows Server x64 VirtualBox 7 guest on SATA port 0 with three vCPUs capped at 40%, low process priority, 6144 MiB RAM and the disk assigned to `ChickenDisk` at 16 MiB/s with discard off. Disable shared folders, clipboard, drag and drop, remote display and all other NICs and serial ports. Reserve the guest MAC and IPv4 address exclusively for this VM. Use two distinct private IPv4 addresses on the same host-only subnet. NIC 1 must start disconnected on the VirtualBox Host-Only Ethernet Adapter, with no forwarding, gateway or external connectivity. Use COM1 as a **client** of the host's current-user named pipe. With this guest powered off run the following, substituting its UUID.

   ```powershell
   & "$env:ProgramFiles\Oracle\VirtualBox\VBoxManage.exe" modifyvm $id --uart1 0x3f8 4 --uart-mode1 client "\\.\pipe\ChickenFXC-$id"
   ```

5. Create a read-only ISO containing `guest.ps1`, `common.ps1`, the same `fxc-identity.exe` and `pins.json` in the root. The JSON is just the inner `pins` object below. Mount it at SATA port 3, device 0. Keep the mounted file in place. Record the SHA-256 hashes of the approved artifacts using `Get-FileHash` and the matching image from `chicken capabilities`. Save the following configuration outside Git. Replace all placeholder values.

   ```json
   {
     "vm": "<VM UUID>",
     "disk": "<SATA disk UUID>",
     "adapter": "<host-only adapter InterfaceGuid>",
     "staging": "C:\\ChickenLab",
     "discHash": "<ISO SHA256>",
     "pins": {
       "guestUser": "<standard guest account name>",
       "guestMac": "<12 hexadecimal digits without separators>",
       "guestIPv4": "<reserved guest IPv4 address>",
       "workerIPv4": "<host-only adapter IPv4 address>",
       "image": "<SDK image>",
       "cli": "<chicken.exe SHA256>",
       "helper": "<fxc-identity.exe SHA256>",
       "test": "<fxc-pair.test.exe SHA256>",
       "fixture": "<windows-fxc-nul.cmake SHA256>"
     }
   }
   ```

6. Run the launcher with `-Enroll` once. In the VM console, sign in with the pinned standard account and start `guest.ps1` from the mounted disc from a dedicated Windows PowerShell console. Wait for readiness, lock the guest and confirm at the host prompt. The launcher checks the serial connection and saves the locked session. Use `-Check` next. Repeat enrollment if you power off or sign out of the guest. The launcher never receives the account password. Keep the configuration and the enrollment disc local. When changing a pin, update both copies and re-enroll the guest.

## Operation and recovery

The launcher verifies the VM identity, disk, guest disc, resource caps and named pipe client PID. The guest accepts a fixed exchange with a fresh request ID. It validates the test pins, LPAC role and guest address. The host generates a one-run CA in memory. Each private key stays on its own machine. Each 35-minute leaf uses its verifier's clock to tolerate an offline VM. The guest shell and its children use only the last virtual CPU.

Windows can start background tasks tens of seconds after a network reconnect. The launcher waits **after the VM has its host-only address**. It samples Windows CPU idle time and available physical memory every second. Both checks require at least 2,048 MiB available throughout the qualifying window. An invalid counter, a gap longer than two seconds or insufficient headroom restarts the quiet window.

| Guest check | Earliest start | Minimum idle CPU | Consecutive quiet samples | Time limit |
|---|---:|---:|---:|---:|
| After the host-only link comes up | 60 s | 70% | 15 | 120 s |
| Immediately before the test, after UAC | 8 s | 80% | 8 | 25 s |

These are extra checks made before submitting a build. They do not reserve credits or replace Chicken's admission or continuous pressure monitoring. A timeout stops the attempt. The host prints the wait and minimum CPU and RAM headroom for each successful window.

If Chicken detects pressure during a job, it can still stop the run and charge for work done. Check `%LOCALAPPDATA%\ChickenPair\last-fxc.log` in the guest for the last project attempt. A failed or interrupted attempt is never resubmitted automatically. Retry once both machines are idle. A successful `-Check` is not a build result.

Normal completion and handled errors stop the owned worker, disconnect the guest, check removal of the temporary rule in both firewall stores, delete run-specific identity files and save the VM. The worker is also bound to a kill-on-close Windows job. A hard shutdown or forcibly killing the elevated helper can prevent cleanup. Before another run, verify the VM is offline, port 7443 is free and the exact printed rule name is absent from both stores. If necessary remove only that run's rule from an elevated shell with `Remove-NetFirewallRule -Name 'Chicken-Strict-FXC-<printed-run-id>'`. Check for leftover session folders named `fxc-<run-id>` in the host vault and the guest's ChickenPair directory. Do not remove ledgers or other firewall rules.

To test the harness logic without a VM, run `go test ./test/virtualbox-fxc/identity` and `.\test\virtualbox-fxc\checks.ps1`. The latter captures the UAC command with a local stub.
