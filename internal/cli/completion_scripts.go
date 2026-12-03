package cli

// The completion scripts are Go constants rather than embedded files because
// the compiler strips carriage returns from raw strings, so a CRLF checkout on
// Windows can't leak into a script. `command tori` skips any shell alias.

// bashCompletion works without the bash-completion package, down to bash 3.2.
// Bash splits COMP_WORDS at "=", ":" and "@" too, so it rejoins the words,
// unquotes them for Tori, and quotes the candidates again.
const bashCompletion = `# bash completion for tori

# Sets REPLY to the word $1 without its quoting. Also sets _tori_quote to a
# quote left open, _tori_quote_at to the text before that quote, and _tori_break
# to the text before the point where readline starts replacing the word.
_tori_unquote() {
    local s=$1 out= q= c n i=0 bt=$'\140'
    _tori_quote_at= _tori_break=
    while ((i < ${#s})); do
        c=${s:i:1}
        n=${s:i+1:1}
        if [[ $q == "'" ]]; then
            if [[ $c == "'" ]]; then q=; else out=$out$c; fi
        elif [[ $q == '"' ]]; then
            if [[ $c == '"' ]]; then
                q=
            elif [[ $c == "\\" ]] && [[ $n == '"' || $n == "\\" || $n == '$' || $n == "$bt" ]]; then
                out=$out$n
                i=$((i + 1))
            else
                out=$out$c
            fi
        elif [[ $c == "'" || $c == '"' ]]; then
            q=$c
            _tori_quote_at=$out
        elif [[ $c == "\\" ]]; then
            out=$out$n
            i=$((i + 1))
        else
            if [[ $COMP_WORDBREAKS == *"$c"* ]]; then
                case $c in
                    '=' | ':') _tori_break=$out$c ;;
                    # Readline keeps "@" as part of the word it replaces.
                    '@') _tori_break=$out ;;
                esac
            fi
            out=$out$c
        fi
        i=$((i + 1))
    done
    _tori_quote=$q
    REPLY=$out
}

# Sets REPLY to $1 escaped for the inside of the open quote $2.
_tori_escape() {
    local s=$1 out= c i=0 bt=$'\140'
    while ((i < ${#s})); do
        c=${s:i:1}
        if [[ $2 == "'" ]]; then
            [[ $c == "'" ]] && c="'\\''"
        elif [[ $c == '"' || $c == "\\" || $c == '$' || $c == "$bt" ]]; then
            c="\\$c"
        fi
        out=$out$c
        i=$((i + 1))
    done
    # Readline takes a candidate ending in the quote as already closed.
    [[ $1 == *"$2" ]] && out=$out$2
    REPLY=$out
}

_tori_complete() {
    local line=${COMP_LINE:0:COMP_POINT} words w gap rest i n=0 REPLY
    local _tori_quote _tori_quote_at _tori_break strip value paths=
    words=()
    COMPREPLY=()

    # Words with no blank between them on the line are one word.
    for ((i = 0; i <= COMP_CWORD; i++)); do
        w=${COMP_WORDS[i]}
        rest=${line#"${line%%[![:space:]]*}"}
        gap=
        [[ $rest != "$line" ]] && gap=1
        if ((i == COMP_CWORD)); then
            w=$rest # only up to the cursor
        else
            line=${rest#*"$w"}
        fi
        if ((n == 0)) || [[ -n $gap ]]; then
            words[n]=$w
            n=$((n + 1))
        else
            words[n-1]=${words[n-1]}$w
        fi
    done
    ((n > 1)) || return 0

    for ((i = 1; i < n - 1; i++)); do
        _tori_unquote "${words[i]}"
        words[i]=$REPLY
    done
    _tori_unquote "${words[n-1]}"
    words[n-1]=$REPLY
    if [[ -n $_tori_quote ]]; then
        strip=$_tori_quote_at
    else
        strip=$_tori_break
    fi

    while IFS= read -r value; do
        case $value in
            $'\tfiles') paths=default ;;
            $'\tdirs') paths=dirnames ;;
        esac
        value=${value%%$'\t'*}
        value=${value:${#strip}}
        [[ -n $value ]] || continue
        if [[ -n $_tori_quote ]]; then
            _tori_escape "$value" "$_tori_quote"
        else
            printf -v REPLY '%q' "$value"
            REPLY=${REPLY//\\,/,} # keep --target lists readable
        fi
        COMPREPLY[${#COMPREPLY[@]}]=$REPLY
    done < <(command tori __complete "${words[@]:1}" 2>/dev/null)

    # Let readline complete paths. Bash 3.2 has no compopt; see below.
    [[ -n $paths ]] && compopt -o "$paths" 2>/dev/null

    if ((${#COMPREPLY[@]} == 1)) && [[ ${words[n-1]} == --* && ${COMPREPLY[0]} == *= ]]; then
        compopt -o nospace 2>/dev/null # bash 4 and later
    fi
    return 0
}

if type compopt >/dev/null 2>&1; then
    complete -F _tori_complete tori
else
    # Bash 3.2 can only fall back to file names whenever Tori offers nothing.
    complete -o default -F _tori_complete tori
fi
`

// zshCompletion works both sourced and autoloaded from $fpath as _tori.
const zshCompletion = `#compdef tori

_tori() {
    local -a args lines values displays open_values open_displays
    local line value desc display
    local -i width=0
    local matcher='m:{a-zA-Z}={A-Za-z}' # Tori already matched ignoring case

    args=("${(@Q)words[2,CURRENT-1]}" "${(Q)PREFIX}")
    lines=("${(@f)$(command tori __complete "${args[@]}" 2>/dev/null)}")

    if [[ ${lines[1]} == $'\t'(files|dirs) ]]; then
        # In --file=path only the path is completed.
        [[ $PREFIX == --*=* ]] && compset -P "${PREFIX%%=*}="
        if [[ ${lines[1]} == $'\tdirs' ]]; then
            _files -/
        else
            _files
        fi
        return
    fi

    for line in "${lines[@]}"; do
        value=${line%%$'\t'*}
        (( ${#value} > width )) && width=${#value}
    done
    for line in "${lines[@]}"; do
        [[ -n $line ]] || continue
        value=${line%%$'\t'*}
        desc=
        [[ $line == *$'\t'* ]] && desc=${line#*$'\t'}
        display=$value
        [[ -n $desc ]] && display="${(r:width:)value}  -- $desc"
        if [[ $value == --*= ]]; then
            open_values+=("$value")
            open_displays+=("$display")
        else
            values+=("$value")
            displays+=("$display")
        fi
    done

    local -i ret=1
    (( ${#values} )) && compadd -l -M "$matcher" -d displays -a values && ret=0
    # No space after a flag that still needs its value.
    (( ${#open_values} )) && compadd -l -S '' -M "$matcher" -d open_displays -a open_values && ret=0
    return ret
}

if [[ ${funcstack[1]} == _tori ]]; then
    _tori "$@" # autoloaded from $fpath
else
    compdef _tori tori # sourced
fi
`

// fishCompletion relies on fish to quote candidates and show descriptions.
const fishCompletion = `# fish completion for tori

function __tori_complete
    set -l words (commandline -opc)
    set -l cur (commandline -ct)
    # Drop the quoting of the word being typed, closing a quote left open.
    set -l plain (string unescape -- "$cur"; or string unescape -- "$cur\""; or string unescape -- "$cur'")
    set -l out (command tori __complete $words[2..-1] "$plain" 2>/dev/null)
    set -l complete_path
    switch "$out[1]"
        case \tfiles
            set complete_path __fish_complete_path
        case \tdirs
            set complete_path __fish_complete_directories
        case '*'
            printf '%s\n' $out
            return
    end
    # The path helpers read their argument as fish code, so they get the word as
    # typed: escapes, quotes, ~ and $VAR included. In --file=path only the path
    # is completed.
    set -l flag (string match -r -- '--[^=]+=' "$plain")
    set -l path (string replace -r -- '^(["\']?)--[^=]+=' '$1' "$cur")
    for line in ($complete_path "$path")
        printf '%s\n' "$flag$line"
    end
end

complete -c tori -f -k -a '(__tori_complete)'
`
