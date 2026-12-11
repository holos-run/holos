# Leave out how long each step took.
s/,? in [0-9.]+(ns|µs|ms|s)$//
# Name the temporary directory of the render the same on every machine.
s#(\.\./)+[^ ']*holos\.render[0-9]+#../holos.render#g
s#/[^ ']*/holos\.render[0-9]+#/tmp/holos.render#g
# Leave out where the holos executable is.
s#/[^ ']*/holos( |'|$)#holos\1#g
