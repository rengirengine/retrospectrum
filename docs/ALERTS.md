# Alerts

## Patterns

Define an alert in `*** Alerts ***`. For example, this alert is raised
when two successive rounds lose pings and cleared when the pattern
stops matching. Add the definition under the existing alerts in the
starter configuration, before `*** Targets ***`.

```
+ repeatedloss
type = loss
pattern = >0%,>0%
edgetrigger = yes
```

To use it, add `repeatedloss` to the `alerts` line of a target or one
of its groups. The starter configuration sets this list at the root of
`*** Targets ***` and sets it again for the Web group. Without
`edgetrigger = yes`, an alert sends a notification after every matching
round. Loss patterns use percentages and `rtt` patterns use the median
round-trip time in milliseconds.

To check the pattern before you use it, enter the packet loss of each
round in percent, oldest first. The last two rounds in this history
have 5% and 10% loss, so the pattern matches.

```sh
retro alerts test --pattern '>0%,>0%' --history '0,5,10'
```

Run `retro alerts explain packetloss` to read the starter alert's pattern
in plain English. Its `*12*` allows up to twelve intervening rounds.
A pattern that begins with `==S` must match from the start of measuring.
Use `--complete-since-start` when testing such a pattern with a history
that contains every round.

## Recipients

Alerts inherit the `to` list of `*** Alerts ***` unless they have their
own. Set `alertee` on a target to add recipients for that target.
A recipient can be an email address, `notification` or `|` followed by
the path of an executable program. retrospectrum checks the recipients
when it loads the configuration. For example, it reports
`to = notifcation` as an error with a suggestion.

Mail is sent through the `sendmail` program in `*** General ***`.
The daemon stops an alert program or sendmail after 60 seconds, together
with the processes it started.

With `to = notification`, the daemon posts alerts in the macOS
Notification Center or through `notify-send` on Linux. The daemon runs
as your user in your login session. A small app in retrospectrum posts the
notifications on macOS, so that they appear as retrospectrum's. The
osascript command posts them as notifications of Script Editor when the
app is missing.

See [Alert state](DESIGN.md#alert-state) for how active alerts survive a
restart and how the daemon handles gaps in the history.

## Alerts on your phone with ntfy

[ntfy](https://ntfy.sh) delivers push notifications to phones and
desktops. Programs publish messages to a topic with an HTTP request. The
ntfy app displays the messages of the topics that you subscribe to.
Choose a name that is hard to guess, because anyone who knows the name
of a topic on ntfy.sh can read it.

Save this script as `/usr/local/bin/retro-ntfy` and make it executable.
Alert programs receive SmokePing's arguments. The sixth argument is
present only for edge-triggered alerts. The script uses it in the title
and posts the loss and round-trip time histories to your topic.
Replace `your-secret-topic` with its name.

```sh
#!/bin/sh
# $1 alert, $2 target, $3 loss history, $4 rtt history, $5 host, $6 1 (raised) or 0 (cleared)
case "$6" in
  1) state="raised" ;;
  0) state="cleared" ;;
  *) state="matched" ;;
esac
[ "$RETROSPECTRUM_ALERT_TEST" = 1 ] && state="tested"
curl -fsS -H "Title: $1 $state on $2" -d "$3, $4" https://ntfy.sh/your-secret-topic
```

Replace the existing `to` line at the top of `*** Alerts ***` in the
starter configuration, before `+ packetloss`.

```
to = notification, |/usr/local/bin/retro-ntfy
```

Run `retro reload` to apply the change. To check delivery, run
`retro alerts send-test packetloss` and look for the test message on
your phone.

[Documentation](README.md)
