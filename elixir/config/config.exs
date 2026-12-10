import Config

# The daemon log covers several days before it is rotated. Therefore, each
# line starts with the date. The default format of Logger starts each
# entry with a line break, which separates the entries with blank lines.
# This format writes one line per entry.
config :logger, :default_formatter, format: "$date $time [$level] $message\n"
