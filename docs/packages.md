# Alpine packages

The Packages workflow (`.github/workflows/packages.yml`) makes the Alpine
packages of dmodem-login for D-PBX and other Alpine systems. It uses the
shared workflow `apk.yml` of D-Modem/.github.

| Package | Contents |
|---|---|
| `dmodem-login` | `/usr/bin/dmodem-login` (static, without PAM), `/etc/dmodem-login/dmodem-login.conf` and `dmodem-login.users` from the samples, and `/var/lib/dmodem-login`. |
| `dmodem-login-openrc` | The service `/etc/init.d/dmodem-login` (`-serve`) and its settings `/etc/conf.d/dmodem-login`, with the cgroup limits. |

The packages are for x86_64, x86, aarch64 and armv7. The version is
`0_git<time of the commit, UTC>`, so each commit on `main` has a newer
version. apk keeps the files in `/etc/dmodem-login` that the sysop
changed.

## Install

The packages are in the shared apk repository of the D-Modem suite
([d-modem.github.io/packages](https://d-modem.github.io/packages/)), with
D-PBX. D-PBX has this repository already. On a different Alpine system,
add the key and the repository of your Alpine branch (for example `v3.23` or
`edge`):

```
wget -O /etc/apk/keys/d-modem-alpine.pub https://d-modem.github.io/apk/keys/d-modem-alpine.pub
echo https://d-modem.github.io/apk/v3.23/d-modem >> /etc/apk/repositories
apk add dmodem-login dmodem-login-openrc
dmodem-login -config /etc/dmodem-login/dmodem-login.conf -check
rc-update add dmodem-login default
rc-service dmodem-login start
```

## The build

The files are in `packaging/alpine/`:

- `APKBUILD`: the package. It sets the paths of the sample settings to
  `/etc/dmodem-login`, `/var/lib/dmodem-login` and `/usr/bin`.
- `dmodem-login.initd` and `dmodem-login.confd`: the OpenRC service.

The workflow does these steps:

1. It builds `./cmd/dmodem-login` for each arch with no cgo.
2. `abuild` makes the packages in an Alpine container.
3. Each Alpine branch that is not at end of life, and edge, installs the
   packages. Then `dmodem-login -check` reads the packaged settings.
4. On `main`, the workflow signs the packages and the indexes with the
   secret `APK_BUILD_PRIVATE_KEY`. It puts them in the `gh-pages`
   branch. Then the site deploys again with them, at
   `https://d-modem.github.io/login/<branch>/login/<arch>/`. Each arch
   keeps 3 versions of each package.

The shared repository collects the new packages every 30 minutes. The
repository of this project, `https://d-modem.github.io/login/<branch>/login/`,
also stays available.

A pull request that changes the program or the packaging builds and
tests the packages with a throwaway key. It publishes nothing.
