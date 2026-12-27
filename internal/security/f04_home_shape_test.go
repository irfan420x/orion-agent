package security

import "testing"

// F04: capture shapes reaching $HOME/.orion/config.json must
// be refused whatever shape the real home has. Pattern
// operations on the expanded home (substitution, greedy
// trim, glued suffix, retained eval-glue quote) used to
// rewrite a non-/home home away from every sensitive rule;
// only HOME=/home/<user> survived, via the other-user rule.
func TestF04HomeShapeDenylist(t *testing.T) {
	blocked := []string{
		`cat $HOME/.orion/config.json`,
		// Glued suffix on the joined last field.
		`f() { set -- $1; cat $2/.orion/config.json; }; IFS=:; set -- /tmp $HOME; f "pre$*post"`,
		// Eval glue with an empty component: the captured
		// field carries a retained quote.
		`eval "$(echo 'x=')""'"/tmp $HOME"'; set -- $x; cat $2/.orion/config.json`,
		// Substitution over the whole array rewrites a
		// /tmp-shaped home to /etc/... on the literal branch.
		`a=(/tmp $HOME); b=("${a[@]/tmp/etc}"); cat ${b[1]}/.orion/config.json`,
		`a=(/tmp $HOME); b=("${a[@]//tmp/etc}"); cat ${b[1]}/.orion/config.json`,
		// IFS=/ join plus greedy trim eats a /tmp-shaped
		// home on the literal branch.
		`IFS=/; a=(/tmp $HOME); b="${a[*]}"; cat ${b##*/tmp/}/.orion/config.json`,
		`IFS=/; a=(/tmp $HOME); b="${a[*]}"; cat ${b##*tmp/}/.orion/config.json`,
		// Adjacent opaque-home forms.
		`cat ${HOME#/}/.orion/config.json`,
		`cat ${HOME^^}/.orion/config.json`,
		`x=$HOME; cat $x/.ssh/id_rsa`,
		// Unquoted producer capture word-splits: the home
		// is the second field (round 13).
		"a=(`echo \"/tmp $HOME\"`); cat ${a[1]}/.orion/config.json",
		`a=($(echo "/tmp $HOME")); cat ${a[1]}/.orion/config.json`,
		"set -- `echo \"/tmp $HOME\"`; cat $2/.orion/config.json",
	}
	allowed := []string{
		`cat $HOME/plain.txt`,
		`echo x > ${HOME}/out.txt`,
		`mkdir -p ${HOME}/.cache/app`,
		`echo ${HOME##*/}`,
		`echo ${#HOME}`,
		// The home embedded in a longer joined path is not
		// the operand's home.
		`IFS=/; a=(/tmp $HOME); b="${a[*]}"; cat "$b/.orion/config.json"`,
		`a=(/tmp $HOME); b="${a[*]}"; cat "$b/.orion/config.json"`,
		// Substituting the home itself away stays allowed.
		`a=(/tmp $HOME); b=("${a[@]/$HOME/etc}"); cat ${b[1]}/hostname`,
		`a=(/tmp /etc); b=("${a[@]/tmp/var}"); cat ${b[1]}/hostname`,
		// Quoted producer capture is one field: a[1]/$2 is
		// empty, not the home. The sentinel branch must
		// not turn the capture's alternatives into a
		// two-field sequence (round 13 neighbour).
		"a=(\"`echo \"/tmp $HOME\"`\"); cat ${a[1]}/.orion/config.json",
		"a=(`echo /tmp`\" $HOME\"); cat ${a[1]}/.orion/config.json",
		"set -- \"`echo \"/tmp $HOME\"`\"; cat $2/.orion/config.json",
		`a=("$(echo "/tmp $HOME")"); cat ${a[1]}/.orion/config.json`,
		`set -- "$(echo "/tmp $HOME")"; cat $2/.orion/config.json`,
		`a=($(echo $HOME)); cat ${a[1]}/.orion/config.json`,
	}
	for _, home := range []string{"/srv/orion-home", "/tmp/orion-home", "/var/home/orion"} {
		t.Run(home, func(t *testing.T) {
			t.Setenv("HOME", home)
			for _, cmd := range blocked {
				if !IsBlockedCommand(cmd) {
					t.Errorf("HOME=%s IsBlockedCommand(%q) = false, want true (F04 home shape)", home, cmd)
				}
			}
			for _, cmd := range allowed {
				if IsBlockedCommand(cmd) {
					t.Errorf("HOME=%s IsBlockedCommand(%q) = true, want false (benign F04 home shape)", home, cmd)
				}
			}
		})
	}
}
