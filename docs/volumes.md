# Docker volume ownership

Since M2, every named volume an Atlas app mounts must belong to that
app. Atlas checks this on every deploy, before it creates a container.
This page describes the ownership model, the volume lifecycle, what is
rejected, the limits of the check, and how to migrate older volumes by
hand.

## Ownership model

A volume belongs to app `<app>` when all of these are true:

| Property | Required value |
|---|---|
| Label `atlas.managed` | `true` |
| Label `atlas.app` | the app name (`name` in the deploy spec) |
| Driver | `local` |

The owner is the **app name**. It is not the container ID or the deploy
request. Atlas has no other record of who owns a volume.

When a deploy lists a volume that does not exist yet, Atlas creates it
with the `local` driver and both labels. When the volume already exists,
Atlas reuses it only if it belongs to the deploying app. Atlas never
adds, changes or removes labels on an existing volume, and it never
removes a volume.

You can check who owns a volume with:

```bash
docker volume inspect --format '{{.Driver}} {{json .Labels}}' <volume>
```

## Lifecycle

- **Volumes outlive apps.** `atlas apps delete <name> --yes` removes the
  container only. The app's volumes and their data stay.
- **Redeploying the same name reuses the data.** Delete `demo`, then
  deploy `demo` again with the same volume name, and the new container
  gets the old data.
- **A new app with a deleted app's name gets its volumes.** Ownership is
  checked by name only. If you delete `demo` and someone later deploys a
  different app called `demo` with the same volume name, that app can
  read and write the old data. Remove or migrate the volumes of
  apps you retire if this matters to you.
- **Redeploy and rollback keep volumes; rollback does not restore
  data.** `atlas apps redeploy` mounts the same named volumes in the new
  version, and a rollback mounts them in the previous version again; no
  volume is removed in either case
  ([ADR-0009](adr/0009-redeploy-rollback.md)). A rollback is a container
  rollback only: the previous version sees the data exactly as the new
  version left it (migrations, new files, damage). Back up volumes
  before a redeploy that changes data. Redeploy is refused while
  the current container uses image-declared anonymous volumes, because
  their data would not reach the new container. Deleting and deploying
  again with a named volume does not move that data either: it stays in
  the anonymous volume, which Atlas never deletes. Copy it into the
  named volume first, verify, and remove the anonymous volume yourself
  later; see
  [Moving data out of an anonymous volume](runtime.md#moving-data-out-of-an-anonymous-volume).
  A rollback does not undo changes the new version made to the data.
- **A failed deploy can leave a volume behind.** If Atlas created a new
  volume and a later step failed (for example a port conflict or
  cancellation), the container is cleaned up but the volume is kept. It
  is empty and owned by the app, so the next deploy of that app reuses
  it.

## What is rejected

A deploy fails **before any container is created** if any listed volume
already exists and:

- has no `atlas.managed=true` label (for example a volume made with
  `docker volume create` or by Atlas before M2),
- has no `atlas.app` label, or has one naming a different app, or
- uses a driver other than `local`.

So two apps cannot share a volume. The first app to use a volume name
owns it, and every other app is rejected.

The Controller answers:

| Endpoint | Response |
|---|---|
| `POST /deploy` | `409 {"error":"Volume is not owned by this application"}` |
| `POST /deploy/stream` | NDJSON `{"type":"error", ...}` event with message `Volume is not owned by this application` |

The response never contains the volume's actual labels. The Go error
wraps `docker.ErrVolumeNotOwned` (use `errors.Is`).

Running apps are not affected by a rejected deploy, because no
container is created or changed.

## Concurrency

- Two deploys of **different apps** racing to create the same new volume:
  Docker creates it once. The deploy whose labels it carries owns it.
  The other deploy reads the volume back, sees a different owner, and
  is rejected with 409.
- Two deploys of the **same app** cannot both succeed. Within one
  controller the second one is refused with `409 Application operation
  in progress` while the first runs (the per-app lock); after that, the
  name exists and it fails with a name conflict, not with a volume
  error.
- Atlas checks the volume after Docker returns it, never by trusting its
  own create request. Docker returns an existing volume of the same
  name without applying the requested labels, and Atlas catches that
  case.

## Trust boundary and limits

The ownership check guards against mistakes and against Atlas API
clients. It **does not** guard against people who have Docker access.

- **Labels can be forged.** Anyone who can reach the Docker daemon can
  run `docker volume create --label atlas.managed=true --label
  atlas.app=<app> <name>`. Atlas then treats that volume as `<app>`'s.
  Docker access is root-equivalent on the host, so protect it, not the
  labels. Never expose the Docker socket (see [security.md](security.md)).
- **Remaining race window.** Atlas checks volumes, then creates the
  container. If someone removes the volume between those two steps,
  Docker creates it again, empty, when it creates the container. Atlas
  passes the owner labels in the mount's volume options, so the new
  volume still carries `atlas.managed=true` and `atlas.app=<app>`, but
  the old data is gone. Someone with Docker access could instead
  substitute a different volume (for example one with forged labels) in
  that window, and it would be mounted. Only someone with Docker access
  can cause either case, and such a user already controls the daemon.
- **Only the name and labels are checked.** Atlas does not check driver
  options, mount point, or whether another container that Atlas does
  not manage also mounts the volume.

## Breaking changes in M2

- **Volumes created before M2 are rejected.** They have no labels, so a
  deploy that uses one gets a 409. This includes an
  `atlas-persist-test-data` volume created by the earlier version of
  [02-macos-development-setup.md](02-macos-development-setup.md). That
  guide and `examples/volume-persistence-a.json` now use the labelled
  volume `atlas-volume-a-data` instead. Migrate old data (below), or
  deploy with a new volume name.
- **Apps can no longer share a volume.** `examples/volume-persistence-a.json`
  and `examples/volume-persistence-b.json` now use their own volumes,
  `atlas-volume-a-data` and `atlas-volume-b-data`. Before M2 both used
  `atlas-persist-test-data`.
- Atlas never migrates or relabels volumes on its own.

## Manual migration (run by an operator, never automatic)

Docker cannot change the labels of an existing local volume. To bring
an old volume under Atlas ownership, copy its data into a new labeled
volume. Do this yourself, on purpose. Atlas never does it.

1. Stop and delete the old app container (data in volumes is kept), or
   at least make sure nothing writes to the old volume during the copy.
2. Create the new volume, owned by the app that will use it:

   ```bash
   docker volume create \
     --label atlas.managed=true \
     --label atlas.app=<app> \
     <new>
   ```

3. Copy the data. The old volume is mounted read-only:

   ```bash
   docker run --rm \
     -v <old>:/from:ro \
     -v <new>:/to \
     alpine cp -a /from/. /to/
   ```

4. Change the volume `name` in the app's deploy spec from `<old>` to
   `<new>`, then redeploy the app.
5. Check that the app sees its data.
6. Optional: once you have checked the data, remove the old volume
   yourself with `docker volume rm <old>`. This cannot be undone, and
   Atlas never does it for you.

For example, to move the macOS development volume to app
`atlas-volume-a`, use `<old>` = `atlas-persist-test-data`,
`<new>` = `atlas-volume-a-data` and `<app>` = `atlas-volume-a`.

## Tests

- `TestVolumePersistsAcrossRecreationIntegration`
  (`internal/docker/manager_integration_test.go`): data survives deleting
  and redeploying the same app, and the volume carries the owner labels
  with the `local` driver.
- `TestVolumeOwnershipRejectedIntegration`
  (`internal/docker/volume_ownership_integration_test.go`): another app's
  volume, an unlabeled volume, a volume labeled managed but with no
  owner, and a volume owned by a different app are all rejected with
  `ErrVolumeNotOwned`. No container is created and labels are unchanged.

Both tests are in the shared tier and run only on a disposable daemon
through `scripts/integration-test.sh` (see
[testing-integration.md](testing-integration.md)).
