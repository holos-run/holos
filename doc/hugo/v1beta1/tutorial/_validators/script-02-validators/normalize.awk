# Holos sorts the lines that name a file by their path, so the line for the
# temporary copy of the manifest is at a place that depends on TMPDIR.  Print it
# after the other position lines, just before the line that ends the list.
/^podinfo: +\.\.\/holos\.render\// { held = $0; next }
/^podinfo: terminating because of errors/ && held != "" { print held; held = "" }
{ print }
