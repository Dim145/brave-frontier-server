// Comparison bench against glaze 6.5.1 (the one of the C++ oracle): each Tv* type of
// vectors.kdl is declared here with the glaze mapper that get_glz_mapper
// (packet-generator/src/generators/cpp/glaze.rs) associates with its KDL type, and the
// server's pkg::glaze helpers (pkgen_glaze_helpers.hpp).
//
// Input (glaze_vectors.in), one line per case "mode type argument" separated by a
// space (the argument runs to the end of the line and may contain spaces):
//   R  <Type> <json>   read glz::read<glz::opts{.error_on_unknown_keys = false}>
//   S  <Type> <json>   read glz::read_json (unknown key = error)
//   O  <Type> <json>   read kOverlayOpts / kStrictOpts (unknown or missing keys
//                      and trailing text rejected)
//   C  <Type> <json>   read kCaptureOpts (unknown keys ignored, trailing text rejected)
//   RX <Type> <hex>    like R, input in hexadecimal (control bytes)
//   WF <Type> <hex>    write a float given by its 32 bits (TvF32Int, TvF32Str)
//   WS <Type> <hex>    write a string given in hexadecimal (TvStr)
//   WD <Type> <ms>     write a pkg::chrono_time (TvDatetime, TvDatetimeUnix)
// Output (glaze_vectors.golden): mode, type, input in hexadecimal, glaze error
// ("ok" otherwise the glz::error_code name), JSON rewritten from the value read (even
// partial) in hexadecimal. Regeneration: see regen_vectors.sh.

#include <pkgen_glaze_helpers.hpp>

#include <bit>
#include <cstdint>
#include <functional>
#include <iostream>
#include <map>
#include <optional>
#include <string>
#include <vector>

enum class TvEnum { Zero = 0, One };

namespace TvStrEnum {
using Type = std::string;
constexpr const auto A = "A";
}

struct TvInner {
    int32_t x;
    std::string s;
};
template <> struct glz::meta<TvInner> {
    using T = TvInner;
    static constexpr auto value = object("x", glz::quoted_num<&T::x>, "s", &T::s);
};

#define TV(NAME, TYPE, MAPPER)                                                                     \
    struct NAME {                                                                                  \
        TYPE v;                                                                                    \
    };                                                                                             \
    template <> struct glz::meta<NAME> {                                                           \
        using T = NAME;                                                                            \
        static constexpr auto value = object("v", MAPPER);                                         \
    };

TV(TvI32Str, int32_t, glz::quoted_num<&T::v>)
TV(TvU32Str, uint32_t, glz::quoted_num<&T::v>)
TV(TvI64Str, int64_t, glz::quoted_num<&T::v>)
TV(TvF32Str, pkg::float32, glz::quoted_num<&T::v>)
TV(TvU64Str, uint64_t, &T::v) // ISO: u64::str has no mapper
TV(TvI32Int, int32_t, &T::v)
TV(TvU32Int, uint32_t, &T::v)
TV(TvI64Int, int64_t, &T::v)
TV(TvU64Int, uint64_t, &T::v)
TV(TvF32Int, pkg::float32, glz_write_f32(&T::v))
TV(TvBoolStr, bool, pkg::glaze::bool_as_string<&T::v>())
TV(TvBoolInt, bool, glz::bools_as_numbers<&T::v>)
TV(TvBool, bool, &T::v)
TV(TvDatetime, pkg::chrono_time, pkg::glaze::datetime<&T::v>())
TV(TvDatetimeUnix, pkg::chrono_time, pkg::glaze::datetime_unix<&T::v>())
TV(TvEnumField, TvEnum, &T::v)
TV(TvStr, std::string, &T::v)
TV(TvStrEnumField, TvStrEnum::Type, &T::v)
TV(TvI32Comma, pkg::string_list<int32_t>, (pkg::glaze::array_string<T, &T::v, ','>))
TV(TvI32Colon, pkg::string_list<int32_t>, (pkg::glaze::array_string<T, &T::v, ':'>))
TV(TvI32At, pkg::string_list<int32_t>, (pkg::glaze::array_string<T, &T::v, '@'>))
TV(TvU32Colon, pkg::string_list<uint32_t>, (pkg::glaze::array_string<T, &T::v, ':'>))
TV(TvStrComma, pkg::string_list<std::string>, (pkg::glaze::array_string<T, &T::v, ','>))
TV(TvStrAt, pkg::string_list<std::string>, (pkg::glaze::array_string<T, &T::v, '@'>))
TV(TvStrEnumComma, pkg::string_list<TvStrEnum::Type>, (pkg::glaze::array_string<T, &T::v, ','>))
TV(TvOptI32Str, std::optional<int32_t>, glz::quoted_num<&T::v>)
TV(TvOptU32Str, std::optional<uint32_t>, glz::quoted_num<&T::v>)
TV(TvOptI32Int, std::optional<int32_t>, &T::v)
TV(TvOptU32Int, std::optional<uint32_t>, &T::v)
TV(TvOptF32Int, std::optional<pkg::float32>, glz_write_f32(&T::v))
TV(TvOptBoolInt, std::optional<bool>, glz::bools_as_numbers<&T::v>)
TV(TvOptBool, std::optional<bool>, &T::v)
TV(TvOptStr, std::optional<std::string>, &T::v)
TV(TvVecI32, std::vector<int32_t>, &T::v)
TV(TvVecU32, std::vector<uint32_t>, &T::v)
TV(TvVecInner, std::vector<TvInner>, &T::v)
TV(TvOptVecInner, std::optional<std::vector<TvInner>>, &T::v)
TV(TvSingle, TvInner, pkg::glaze::single_array<&T::v>())
TV(TvOptSingle, std::optional<TvInner>, pkg::glaze::single_array<&T::v>())
TV(TvInnerField, TvInner, &T::v)
TV(TvOptInner, std::optional<TvInner>, &T::v)

struct TvEmpty {};
template <> struct glz::meta<TvEmpty> {
    static constexpr auto value = glz::object();
};

struct TvMulti {
    std::optional<std::string> o1;
    std::optional<int32_t> o2;
    int32_t a;
    std::optional<std::string> o3;
    TvInner b;
};
template <> struct glz::meta<TvMulti> {
    using T = TvMulti;
    static constexpr auto value = object("o1", &T::o1, "o2", glz::quoted_num<&T::o2>, "a", &T::a, "o3",
                                         &T::o3, "b", pkg::glaze::single_array<&T::b>());
};

static std::string hex(const std::string& s)
{
    static const char* digits = "0123456789abcdef";
    std::string out;
    for (unsigned char c : s) {
        out += digits[c >> 4];
        out += digits[c & 15];
    }
    return out;
}

static std::string unhex(const std::string& s)
{
    std::string out;
    for (size_t i = 0; i + 1 < s.size(); i += 2)
        out += char(std::stoi(s.substr(i, 2), nullptr, 16));
    return out;
}

// The pkg::glaze helpers bind a non-const reference to the member: the server
// always writes non-const objects, and the copy s is non-const too.
// Options of the overlay files (archive/MissionOverlay.cpp, forge/ArchiveOverlay.hpp)
// and of the captures (forge/Capture.cpp).
struct OverlayOpts : glz::opts {
    bool validate_trailing_whitespace = true;
};
constexpr OverlayOpts kOverlayOpts = [] {
    OverlayOpts opts{};
    opts.error_on_missing_keys = true;
    return opts;
}();
struct CaptureOpts : glz::opts {
    bool validate_trailing_whitespace = true;
};
constexpr CaptureOpts kCaptureOpts = [] {
    CaptureOpts opts{};
    opts.error_on_unknown_keys = false;
    return opts;
}();

template <class S> static std::string write(S s)
{
    std::string out;
    if (auto ec = glz::write_json(s, out); ec)
        return "!" + glz::format_error(ec.ec);
    return out;
}

template <class S> static void readCase(const std::string& mode, const std::string& name, const std::string& input)
{
    S s{};
    std::string buf = input;
    glz::error_ctx ec;
    if (mode == "S")
        ec = glz::read<glz::opts{}>(s, buf);
    else if (mode == "O")
        ec = glz::read<kOverlayOpts>(s, buf);
    else if (mode == "C")
        ec = glz::read<kCaptureOpts>(s, buf);
    else
        ec = glz::read<glz::opts{.error_on_unknown_keys = false}>(s, buf);
    std::cout << mode << '\t' << name << '\t' << hex(input) << '\t' << (ec ? glz::format_error(ec.ec) : "ok")
              << '\t' << hex(write(s)) << '\n';
}

static void out(const std::string& mode, const std::string& name, const std::string& arg, const std::string& json)
{
    std::cout << mode << '\t' << name << '\t' << hex(arg) << "\tok\t" << hex(json) << '\n';
}

int main()
{
    std::map<std::string, std::function<void(const std::string&, const std::string&)>> readers;
#define REG(NAME) readers[#NAME] = [](const std::string& m, const std::string& in) { readCase<NAME>(m, #NAME, in); };
    REG(TvI32Str) REG(TvU32Str) REG(TvI64Str) REG(TvF32Str) REG(TvU64Str) REG(TvI32Int) REG(TvU32Int)
    REG(TvI64Int) REG(TvU64Int) REG(TvF32Int) REG(TvBoolStr) REG(TvBoolInt) REG(TvBool) REG(TvDatetime)
    REG(TvDatetimeUnix) REG(TvEnumField) REG(TvStr) REG(TvStrEnumField) REG(TvI32Comma) REG(TvI32Colon)
    REG(TvI32At) REG(TvU32Colon) REG(TvStrComma) REG(TvStrAt) REG(TvStrEnumComma) REG(TvOptI32Str)
    REG(TvOptU32Str) REG(TvOptI32Int) REG(TvOptU32Int) REG(TvOptF32Int) REG(TvOptBoolInt) REG(TvOptBool)
    REG(TvOptStr) REG(TvVecI32) REG(TvVecU32) REG(TvVecInner) REG(TvOptVecInner) REG(TvSingle)
    REG(TvOptSingle) REG(TvInnerField) REG(TvOptInner) REG(TvEmpty) REG(TvMulti)

    std::string line;
    while (std::getline(std::cin, line)) {
        if (line.empty() || line[0] == '#')
            continue;
        const auto t1 = line.find(' ');
        const auto t2 = line.find(' ', t1 + 1);
        const std::string mode = line.substr(0, t1);
        const std::string name = line.substr(t1 + 1, t2 - t1 - 1);
        const std::string arg = line.substr(t2 + 1);
        if (mode == "R" || mode == "S" || mode == "O" || mode == "C") {
            readers.at(name)(mode, arg);
        }
        else if (mode == "RX") {
            readers.at(name)("RX", unhex(arg));
        }
        else if (mode == "WF") {
            const float f = std::bit_cast<float>(uint32_t(std::stoul(arg, nullptr, 16)));
            if (name == "TvF32Int")
                out(mode, name, arg, write(TvF32Int{f}));
            else
                out(mode, name, arg, write(TvF32Str{f}));
        }
        else if (mode == "WS") {
            out(mode, name, arg, write(TvStr{unhex(arg)}));
        }
        else if (mode == "WD") {
            const pkg::chrono_time t{std::chrono::milliseconds(std::stoll(arg))};
            if (name == "TvDatetime")
                out(mode, name, arg, write(TvDatetime{t}));
            else
                out(mode, name, arg, write(TvDatetimeUnix{t}));
        }
    }
}
