# Moving from SmokePing

retrospectrum stores the same numbers as SmokePing for the same pings.
Therefore, you can import the history of an old SmokePing target and
continue it with new data. We verify this property with tests against
independent sources of truth, as described in
[Contributing](CONTRIBUTING.md#tests).

## Using an existing configuration

retrospectrum reads your SmokePing configuration. Check it first in its
current location.

```sh
retro config check --config /etc/smokeping/config
```

To keep using that file, set its path in the shell from which you run
retro. This also keeps relative `@include` paths working.

```sh
export RETROSPECTRUM_CONFIG=/etc/smokeping/config
```

If you copy the configuration to the [default location](CONFIGURATION.md#file-locations)
instead, copy the included files with it and keep their relative paths.
Keep `datadir` in `*** General ***` to use the old data directory, or
remove the line from your copy to use retro's default. The daemon needs
write access to the chosen directory. retrospectrum data files have the
extension `.sprrd`, so they can be in the same directory as the old
rrdtool files.

## Importing the history of a target

Dump the target's RRD file as XML on the computer that holds the
SmokePing database.

```sh
rrdtool dump /var/lib/smokeping/Group/Target.rrd > Target.xml
```

Copy `Target.xml` to the computer that runs retrospectrum. Import the
dump before starting the daemon, while the target has no retrospectrum
data file. Substitute the identifier from your configuration for
`Group.Target`. `retro config explain` lists the identifiers.

```sh
retro import-rrdtool Target.xml --target Group.Target
```

The target's `step` and `pings` must remain the same as in SmokePing,
because the layout of the archives depends on the step and the number of
pings. The import stops with an error if either value differs. If the
destination already has data, the import also stops. `--overwrite`
replaces that target's entire history with the contents of the dump.

The median is defined as in SmokePing (the upper median for an even
count), so that graphs do not jump where new data follows imported data.

After the import, run `retro start` to continue measuring. The probe
waits for its scheduled round because it already has a data file.
See [First measurements](USAGE.md#reading-the-first-round) to read the
results.

## Compatibility

* retrospectrum ignores `*** Slaves ***`, because it does not implement
  SmokePing's master-slave mode.
* Settings for the web interface, such as `*** Presentation ***`, `menu`
  and `remark`, are ignored with a warning.
* Alert mail is sent only through the sendmail program. The settings
  `mailhost`, `mailuser` and `mailpass` are ignored with a warning.
  Set `sendmail` to the full path of your mail program.
* SmokePing's other probe types, such as EchoPingHttp, are not available.
  The error message for such a type contains the list of known types.

The Curl probe fetches the URL with Go's HTTP client. `binary` and
`extraargs` are errors in a Curl section, because the probe does not run
the curl program. Curl options such as `--interface` or `--resolve` do
not have an equivalent. Use `urlformat` to set the URL and `expect`
to require text in the response body. `retro probes Curl` lists these
and the other settings, including their defaults.

[Documentation](README.md)
