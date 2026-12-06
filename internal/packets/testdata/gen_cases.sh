#!/usr/bin/env bash
# Writes glaze_vectors.in (glaze comparison cases, see glaze_vectors.cpp) to
# standard output. Called by regen_vectors.sh.
set -euo pipefail
echo "# Cas de comparaison glaze (voir glaze_vectors.cpp). Format : mode type argument."
INTS='0 -0 1 -1 01 00 007 10 2147483647 2147483648 -2147483648 -2147483649 4294967295 4294967296 5000000000 9999999999 99999999999 1e3 1E3 1e+3 1e-3 1.5 1.0 1e9 1e10 5e9 -0e5 -1e2 2e9 3e9 4e9 1e999 1e256 12abc +1 9223372036854775807 9223372036854775808 -9223372036854775808 -9223372036854775809 18446744073709551615 18446744073709551616 99999999999999999999 1e18 1e19 1e20 -1e18 -9e18 123456789012 null true "12" [] {} 1e 1e+ -'
for t in TvI32Int TvU32Int TvI64Int TvU64Int TvU64Str TvEnumField; do for v in $INTS; do echo "R $t {\"v\":$v}"; done; done
for t in TvI32Str TvU32Str TvI64Str; do
    for v in $INTS; do echo "R $t {\"v\":\"$v\"}"; done
    echo "R $t {\"v\":\" 12\"}"; echo "R $t {\"v\":\"12 \"}"; echo "R $t {\"v\":12}"; echo "R $t {\"v\":null}"; echo "R $t {\"v\":\"\"}"
done
FLOATS='0 -0 0.0 1 1.5 0.1 1e10 1E10 1e-7 1.5e+2 3.4028235e38 3.4028236e38 3.5e38 1e39 1e-45 1e-46 1e-50 0.000001 123456789 16777217 1. .5 01.5 00 -01 1e - -.5 2.5e-3 null 1.0000001 0.30000001192092896 340282356779733661637539395458142568448 0.0000000000000000000000000000000000000000000001 1e0 1E+0'
for v in $FLOATS; do echo "R TvF32Int {\"v\":$v}"; echo "R TvF32Str {\"v\":\"$v\"}"; done
echo 'R TvF32Str {"v":1.5}'; echo 'R TvF32Str {"v":" 1.5"}'
for v in null 1.5 '"1.5"'; do echo "R TvOptF32Int {\"v\":$v}"; done
for b in 00000000 80000000 3f800000 3fc00000 3dcccccd 501502f9 4cbebc20 4e6e6b28 358637bd 33d6bf95 7f7fffff 00000001 00800000 7f800000 ff800000 7fc00000 4b800001 42f6e979 c2f6e979 3f000000 3e800000 447a0000 461c4000 49742400 4b189680 3a83126f 38d1b717 37a7c5ac 4f000000 5f000000 2edbe6ff 3f7fffff 4cbebc21 4d000000 4e000000 4f800000 3c23d70a 3e4ccccd 4479ffff 34000000 497423f0 4e6e6b29 4e6e6b27 35c49ba6 3727c5ac 358637be; do
    echo "WF TvF32Int $b"; echo "WF TvF32Str $b"
done
for v in true false 1 0 '"true"' tru fals falsee null t; do echo "R TvBool {\"v\":$v}"; done
for v in 1 0 2 10 true '"1"' -1 01; do echo "R TvBoolInt {\"v\":$v}"; done
for v in '"1"' '"0"' '"true"' '""' 1 0 '"10"' '"01"' null '" 1"'; do echo "R TvBoolStr {\"v\":$v}"; done
for v in null 1 0 2; do echo "R TvOptBoolInt {\"v\":$v}"; done
for v in null true false nul; do echo "R TvOptBool {\"v\":$v}"; done
cat <<'EOF'
R TvStr {"v":"abc"}
R TvStr {"v":""}
R TvStr {"v":"a\"b"}
R TvStr {"v":"a\\b"}
R TvStr {"v":"a\/b"}
R TvStr {"v":"\b\f\n\r\t"}
R TvStr {"v":"é"}
R TvStr {"v":"€"}
R TvStr {"v":"😀"}
R TvStr {"v":"\ud83d"}
R TvStr {"v":"\udc00"}
R TvStr {"v":"\ud83dx"}
R TvStr {"v":"\u0000"}
R TvStr {"v":"\x"}
R TvStr {"v":"\uZZZZ"}
R TvStr {"v":"é"}
R TvStr {"v":123}
R TvStr {"v":null}
R TvStr {"v":"unterminated
R TvStr {"v":"long string with \"escapes\" and more than eight bytes"}
R TvStr {"v":"ééééé long enough to use the padded path"}
R TvStrEnumField {"v":"A"}
R TvStrEnumField {"v":"B"}
R TvStrEnumField {"v":""}
EOF
for raw in '{"v":"a\001b"}' '{"v":"abcdefghij\001klm"}' '{"v":"a\tb"}' '{"v":"\377\376"}' '{"v":1}   ' '{"v":"x"}\000junk'; do
    echo "RX TvStr $(printf "$raw" | od -An -tx1 | tr -d ' \n')"
done
for s in 616263 22 5c 2f 0a 09 0d 08 0c 01 00 1f 7f c3a9 e282ac ff 6162630a 30313233343536370a 3031323334353637383901 303132333435363738390a 012345 3031323334353601 30313233343536373801 22222222222222222222 41424344454647480142434445464748 e280a8e280a9 3c3e26 4142434445464748494a4b01 4142434445464701 41424344454601; do
    echo "WS TvStr $s"
done
echo "WS TvStr "
cat <<'EOF'
R TvDatetime {"v":"2024-02-29 12:34:56"}
R TvDatetime {"v":"2023-02-29 00:00:00"}
R TvDatetime {"v":"0000-00-00 00:00:00"}
R TvDatetime {"v":"2024-1-5 3:4:5"}
R TvDatetime {"v":"2024-01-01T00:00:00"}
R TvDatetime {"v":"2024-01-01  00:00:00"}
R TvDatetime {"v":"2024-01-01 00:00:00.123"}
R TvDatetime {"v":"2024-01-01 00:00:00.5"}
R TvDatetime {"v":"2024-01-01 00:00:00.1239"}
R TvDatetime {"v":"2024-01-01 00:00:00xyz"}
R TvDatetime {"v":"1969-12-31 23:59:59"}
R TvDatetime {"v":"10000-01-01 00:00:00"}
R TvDatetime {"v":""}
R TvDatetime {"v":123}
R TvDatetime {"v":"2024-13-01 00:00:00"}
R TvDatetime {"v":"2024-12-31 24:00:00"}
R TvDatetime {"v":"2024-12-31 23:60:00"}
R TvDatetime {"v":"2024-12-31 23:59:60"}
R TvDatetime {"v":"0001-01-01 00:00:00"}
R TvDatetime {"v":"-001-01-01 00:00:00"}
R TvDatetime {"v":" 2024-01-01 00:00:00"}
R TvDatetime {"v":"2024-01-01 00:00"}
R TvDatetime {"v":"2024-01-01"}
R TvDatetime {"v":"1970-01-01 00:00:00"}
R TvDatetime {"v":"2024-02-30 00:00:00"}
R TvDatetime {"v":"2024-04-31 00:00:00"}
R TvDatetime {"v":"+2024-01-01 00:00:00"}
R TvDatetime {"v":"2024-01-01 00:00:00 "}
R TvDatetime {"v":"2024-01-01\t00:00:00"}
R TvDatetime {"v":"2024-01-01\n00:00:00"}
R TvDatetime {"v":"2024-01-01 00:00:05.000"}
R TvDatetime {"v":"2024-01-01 0:0:0"}
R TvDatetime {"v":"24-01-01 00:00:00"}
R TvDatetime {"v":"02024-01-01 00:00:00"}
R TvDatetime {"v":"2024-001-01 00:00:00"}
R TvDatetime {"v":null}
EOF
for ms in 0 1000 -1000 -1 1709210096000 1709210096999 253402300799000 253402300800000 -62135596800000 -62167219200000 -62167219201000 4102444800000 999 -999 -1001 -86400000; do
    echo "WD TvDatetime $ms"; echo "WD TvDatetimeUnix $ms"
done
for v in 0 1700000000 -1 '"1700000000"' 1.5 1e3 18446744073709551615 9223372036854775807 9223372036854775808 null abc 01 '[]'; do echo "R TvDatetimeUnix {\"v\":$v}"; done
for v in '""' '"1,2,3"' '"1,,2"' '",1"' '"1,"' '"-1,2"' '"+1"' '" 1"' '"007"' '"1\\,2"' '"2147483648"' '"a"' 123 null '"1,2,"' '","' '"-0"' '"1,a"' '"1,2147483648,3"'; do echo "R TvI32Comma {\"v\":$v}"; done
for v in '"1:2"' '"1,2"' '""'; do echo "R TvI32Colon {\"v\":$v}"; done
for v in '"1@2@3"' '"@"'; do echo "R TvI32At {\"v\":$v}"; done
for v in '"1:2"' '"-1"' '"4294967295"' '"4294967296"' '"-0"'; do echo "R TvU32Colon {\"v\":$v}"; done
for v in '""' '"a,b"' '"a,,b"' '",a"' '"a,"' '","' '"a\"b,c"' '"a\\,b"' '"é,é"' '"a\nb"'; do echo "R TvStrComma {\"v\":$v}"; done
echo 'R TvStrAt {"v":"a@b"}'; echo 'R TvStrEnumComma {"v":"A,B"}'
for v in null '"12"' '" 12"' '"12 "' 12 '""' nul '"-5"' '"\t12"'; do echo "R TvOptI32Str {\"v\":$v}"; done
for v in null '"12"' '" 12"' '"-1"'; do echo "R TvOptU32Str {\"v\":$v}"; done
for v in null 12 '"12"'; do echo "R TvOptI32Int {\"v\":$v}"; done
for v in null 7; do echo "R TvOptU32Int {\"v\":$v}"; done
for v in null '"x"' 1; do echo "R TvOptStr {\"v\":$v}"; done
for v in '[]' '[1,2]' '[1,]' '[,1]' null '[1 2]' '[ 1 , 2 ]' '[1,2,]' '[1' '[' '[1,2' '[1,2,3,4,5,6,7,8,9]'; do echo "R TvVecI32 {\"v\":$v}"; done
for v in '[1]' '[-1]'; do echo "R TvVecU32 {\"v\":$v}"; done
for v in '[]' '[{"x":"1","s":"a"}]' '[{"x":"1"},{"s":"b"}]' '[{}]' '[null]' '[{"x":1}]'; do echo "R TvVecInner {\"v\":$v}"; done
for v in null '[]' '[{"x":"1"}]'; do echo "R TvOptVecInner {\"v\":$v}"; done
for v in '[]' '[{}]' '[{"x":"5"}]' '[{"x":"5"},{"x":"6"}]' '[{"x":"5"},]' '{"x":"5"}' null '[null]' '[{"x":"5","s":"q"}]' '[{"x":5}]' '[ {"x":"5"} ]' '[{"x":"5"}'; do echo "R TvSingle {\"v\":$v}"; done
for v in '[null]' '[{"x":"5"}]' '[]' null '[{"x":"5"},{"x":"6"}]'; do echo "R TvOptSingle {\"v\":$v}"; done
for v in '{}' '{"x":"5"}' null '[]' '{"x":"5","x":"6"}' '{"s":"a","x":"5"}' '{"x":"5",}' '{"x" : "5" , "s" : "t"}'; do echo "R TvInnerField {\"v\":$v}"; done
for v in null '{}' '{"x":"7"}'; do echo "R TvOptInner {\"v\":$v}"; done
cat <<'EOF'
R TvEmpty {}
R TvEmpty {"a":1}
R TvEmpty { }
R TvEmpty {"a":{"b":[1,2]},"c":"d"}
S TvEmpty {}
S TvEmpty {"a":1}
R TvMulti {"a":1,"b":[{"x":"1","s":""}]}
R TvMulti {"o3":"z","a":2,"b":[{}]}
R TvMulti {"o1":"x","o2":"3","a":1,"o3":"y","b":[{}]}
R TvMulti {}
R TvMulti {"o2":"4"}
R TvI32Int {"zz":1,"v":2}
R TvI32Int {"zz":{"a":[1,2]},"v":2}
R TvI32Int {"zz":[{"}":1}],"v":2}
R TvI32Int {"zz":,"v":2}
R TvI32Int {"zz":abc def,"v":2}
R TvI32Int {"zz":"a\"b","v":2}
R TvI32Int {"v":1,}
R TvI32Int {"v":1}trailing
R TvI32Int   {"v":1}
R TvI32Int {"v":1,"v":2}
R TvI32Int {"v":1 , "w":2}
R TvI32Int {"v" :1}
R TvI32Int {"v": 1}
R TvI32Int {}
R TvI32Int {"v":1}}
R TvI32Int {"v":1
R TvI32Int {"v":
R TvI32Int {"v"
R TvI32Int {
R TvI32Int []
R TvI32Int null
R TvI32Int {"zz":1,"zz2":[1,{"a":"]"}],"v":3}
R TvI32Int {"zz":"}","v":4}
R TvI32Int {"zz":tru{e},"v":5}
R TvI32Int {"v":6}
R TvI32Int {"v":7,"zz":[1,2}
R TvI32Int {"zz":[1,{"a":2]],"v":8}
R TvI32Int {"zz":{"a":[}],"v":9}
R TvI32Int {"vv":1,"v":10}
R TvI32Int {"v ":1}
S TvI32Int {"zz":1,"v":2}
S TvI32Int {"v":2}
S TvI32Int {}
S TvI32Int {"v":2,"zz":1}
EOF
echo "R TvI32Int "
# Options of the override files (O) and of the captures (C).
cat <<'EOF'
O TvMulti {"a":1,"b":[{"x":"1","s":"y"}]}
O TvMulti {"a":1}
O TvMulti {"b":[{"x":"1","s":"y"}]}
O TvMulti {}
O TvMulti {"a":1,"b":[{"x":"1"}]}
O TvMulti {"o1":"x","a":1,"b":[{"x":"1","s":"y"}]}
O TvMulti {"a":1,"b":[{"x":"1","s":"y"}],"zz":1}
O TvInnerField {"v":{"x":"1"}}
O TvInnerField {"v":{"x":"1","s":"a"}}
O TvOptI32Str {}
O TvOptStr {}
O TvOptSingle {}
O TvOptSingle {"v":[null]}
O TvI32Comma {}
O TvDatetime {}
O TvBoolStr {}
O TvVecInner {"v":[{"x":"1"}]}
O TvOptVecInner {"v":[{"s":"a"}]}
O TvOptInner {"v":{}}
O TvEmpty {}
O TvI32Int {"v":1}
O TvI32Int {"v":1} 
O TvI32Int {"v":1}x
O TvI32Int {"v":1}}
C TvI32Int {"v":1,"zz":2}
C TvI32Int {"v":1} 
C TvI32Int {"v":1}x
C TvI32Int {}
EOF
echo "RX TvI32Int $(printf '{"v":1}\n' | od -An -tx1 | tr -d ' \n')"
