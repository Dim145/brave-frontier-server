// libstdc++ reference vectors (GCC 14, like the oracle) for internal/util:
// engines, seed_seq, distributions, shuffle, std::hash<std::string>, std::sort.
// Compiled and run by regen_vectors.sh; the output is stdcxx_vectors.golden.
//
// One line per case: "<case> <parameters> : <results>". The parameters
// are enough for the Go test to redo the computation; floats are in %a.

#include <algorithm>
#include <cinttypes>
#include <cstdint>
#include <cstdio>
#include <functional>
#include <numeric>
#include <random>
#include <string>
#include <utility>
#include <vector>

static std::string hex(const std::string& s)
{
	static const char* digits = "0123456789abcdef";
	std::string out;
	for (unsigned char c : s)
	{
		out += digits[c >> 4];
		out += digits[c & 15];
	}
	return out.empty() ? "-" : out;
}

template <typename T>
static std::string joined(const std::vector<T>& v)
{
	std::string out;
	for (size_t i = 0; i < v.size(); ++i)
	{
		if (i)
			out += ',';
		out += std::to_string(v[i]);
	}
	return out.empty() ? "-" : out;
}

static void mt32(uint32_t seed, unsigned long long skip, int n)
{
	std::mt19937 g(seed);
	g.discard(skip);
	std::printf("mt32 seed=%u skip=%llu n=%d :", seed, skip, n);
	for (int i = 0; i < n; ++i)
		std::printf(" %lu", static_cast<unsigned long>(g()));
	std::printf("\n");
}

static void mt32seq(const std::vector<uint32_t>& seq, int n)
{
	std::seed_seq s(seq.begin(), seq.end());
	std::mt19937 g(s);
	std::printf("mt32seq seq=%s n=%d :", joined(seq).c_str(), n);
	for (int i = 0; i < n; ++i)
		std::printf(" %lu", static_cast<unsigned long>(g()));
	std::printf("\n");
}

static void mt64(uint64_t seed, int n)
{
	std::mt19937_64 g(seed);
	std::printf("mt64 seed=%" PRIu64 " n=%d :", seed, n);
	for (int i = 0; i < n; ++i)
		std::printf(" %lu", static_cast<unsigned long>(g()));
	std::printf("\n");
}

static void mt64seq(const std::vector<uint32_t>& seq, int n)
{
	std::seed_seq s(seq.begin(), seq.end());
	std::mt19937_64 g(s);
	std::printf("mt64seq seq=%s n=%d :", joined(seq).c_str(), n);
	for (int i = 0; i < n; ++i)
		std::printf(" %lu", static_cast<unsigned long>(g()));
	std::printf("\n");
}

static void seedseq(const std::vector<uint32_t>& seq, size_t n)
{
	std::seed_seq s(seq.begin(), seq.end());
	std::vector<uint32_t> out(n);
	s.generate(out.begin(), out.end());
	std::printf("seedseq seq=%s n=%zu :", joined(seq).c_str(), n);
	for (auto v : out)
		std::printf(" %u", v);
	std::printf("\n");
}

static void hash(const std::string& s)
{
	std::printf("hash str=%s : %zu\n", hex(s).c_str(), std::hash<std::string>{}(s));
}

template <typename Engine, typename T>
static void uniform(const char* eng, const char* type, uint64_t seed, T a, T b, int n)
{
	Engine g(seed);
	std::uniform_int_distribution<T> d(a, b);
	std::printf("uniform eng=%s seed=%" PRIu64 " type=%s a=%s b=%s n=%d :", eng, seed, type,
		std::to_string(a).c_str(), std::to_string(b).c_str(), n);
	for (int i = 0; i < n; ++i)
		std::printf(" %s", std::to_string(d(g)).c_str());
	std::printf("\n");
}

template <typename Engine>
static void shuffle(const char* eng, uint64_t seed, size_t n)
{
	Engine g(seed);
	std::vector<uint64_t> v(n);
	std::iota(v.begin(), v.end(), 0);
	std::shuffle(v.begin(), v.end(), g);
	if (n <= 400)
	{
		std::printf("shuffle eng=%s seed=%" PRIu64 " n=%zu : %s\n", eng, seed, n, joined(v).c_str());
		return;
	}
	uint64_t sum = 0;
	for (size_t i = 0; i < n; ++i)
		sum += (i + 1) * v[i] * 2654435761u;
	std::printf("shufflesum eng=%s seed=%" PRIu64 " n=%zu : %" PRIu64 "\n", eng, seed, n, sum);
}

template <typename Engine>
static void canonical(const char* eng, uint64_t seed, int n)
{
	Engine g(seed);
	std::printf("canonical eng=%s seed=%" PRIu64 " n=%d :", eng, seed, n);
	for (int i = 0; i < n; ++i)
		std::printf(" %a", std::generate_canonical<double, 53>(g));
	std::printf("\n");
}

static void bernoulli(uint32_t seed, double p, int n)
{
	std::mt19937 g(seed);
	std::bernoulli_distribution d(p);
	std::printf("bernoulli eng=mt32 seed=%u p=%a n=%d :", seed, p, n);
	for (int i = 0; i < n; ++i)
		std::printf(" %d", d(g) ? 1 : 0);
	std::printf("\n");
}

static void ureal(uint32_t seed, double a, double b, int n)
{
	std::mt19937 g(seed);
	std::uniform_real_distribution<double> d(a, b);
	std::printf("ureal eng=mt32 seed=%u a=%a b=%a n=%d :", seed, a, b, n);
	for (int i = 0; i < n; ++i)
		std::printf(" %a", d(g));
	std::printf("\n");
}

static void discrete(uint32_t seed, const std::vector<double>& w, int n)
{
	std::mt19937 g(seed);
	std::discrete_distribution<int> d(w.begin(), w.end());
	std::string ws;
	for (size_t i = 0; i < w.size(); ++i)
	{
		char buf[64];
		std::snprintf(buf, sizeof buf, "%s%a", i ? "," : "", w[i]);
		ws += buf;
	}
	std::printf("discrete eng=mt32 seed=%u w=%s n=%d :", seed, ws.empty() ? "-" : ws.c_str(), n);
	for (int i = 0; i < n; ++i)
		std::printf(" %d", d(g));
	std::printf("\n");
}

// The pick of Friends.cpp and Gifts.hpp: seed_seq of two truncated std::hash.
static void hashpick(const std::string& user, const std::string& day, size_t size, int n)
{
	std::seed_seq seed{ static_cast<uint32_t>(std::hash<std::string>{}(user)),
		static_cast<uint32_t>(std::hash<std::string>{}(day)) };
	std::mt19937 rng(seed);
	std::uniform_int_distribution<size_t> pick(0, size - 1);
	std::printf("hashpick user=%s day=%s size=%zu n=%d :", hex(user).c_str(), hex(day).c_str(), size, n);
	for (int i = 0; i < n; ++i)
		std::printf(" %zu", pick(rng));
	std::printf("\n");
}

// std::sort of (key, rank) pairs compared on the key alone: the final order
// of the ranks reveals the algorithm (unstable).
static std::vector<int> keysFrom(uint32_t seed, size_t n, int range, int pattern)
{
	std::mt19937 g(seed);
	std::vector<int> keys(n);
	for (size_t i = 0; i < n; ++i)
	{
		switch (pattern)
		{
		case 0: keys[i] = static_cast<int>(g() % static_cast<uint32_t>(range)); break;
		case 1: keys[i] = static_cast<int>(i < n / 2 ? i : n - i) % range; break; // organ pipe
		case 2: keys[i] = static_cast<int>(i % static_cast<size_t>(range)); break;  // sawtooth
		default: keys[i] = static_cast<int>(n - i) % range; break;                 // decreasing
		}
	}
	return keys;
}

static void sortcase(const char* name, const std::vector<int>& keys, bool heap)
{
	std::vector<std::pair<int, int>> v;
	for (size_t i = 0; i < keys.size(); ++i)
		v.emplace_back(keys[i], static_cast<int>(i));
	const auto byKey = [](const std::pair<int, int>& a, const std::pair<int, int>& b) { return a.first < b.first; };
	if (heap)
		std::__partial_sort(v.begin(), v.end(), v.end(), __gnu_cxx::__ops::__iter_comp_iter(byKey));
	else
		std::sort(v.begin(), v.end(), byKey);
	std::vector<int> order;
	for (const auto& [k, i] : v)
		order.push_back(i);
	std::printf("%s keys=%s : %s\n", name, joined(keys).c_str(), joined(order).c_str());
}

int main()
{
	mt32(5489, 0, 20);
	mt32(5489, 9999, 1);
	mt32(0x6BF5EC7u, 0, 20);
	mt32(0, 0, 5);
	mt32(0xFFFFFFFFu, 0, 5);
	mt32(1, 623, 5);

	mt32seq({}, 10);
	mt32seq({ 1 }, 10);
	mt32seq({ 1, 2, 3, 4 }, 10);
	mt32seq({ 0xFFFFFFFFu, 0, 12345, 678910, 1 }, 10);

	mt64(5489, 10);
	mt64(42, 10);
	mt64seq({ 7, 8, 9 }, 10);

	seedseq({}, 0);
	seedseq({}, 1);
	seedseq({}, 5);
	seedseq({ 1, 2, 3 }, 1);
	seedseq({ 1, 2, 3 }, 2);
	seedseq({ 1, 2, 3 }, 8);
	seedseq({ 10, 20 }, 39);
	seedseq({ 10, 20 }, 68);
	seedseq({ 3141592653u, 2718281828u, 1414213562u }, 624);

	for (const auto* s : { "", "a", "ab", "abc", "abcd", "abcdefg", "abcdefgh", "abcdefghi",
		"0123456789abcdef", "0123456789abcdefX", "AoB4IUwO", "n9ZMPC0t", "2026-11-07",
		"20261107", "DCF00001", "gumi:user/42" })
		hash(s);
	hash(std::string("\x00\x01\xff\x80", 4));
	hash("\xc3\xa9t\xc3\xa9 \xe6\x97\xa5\xe6\x9c\xac");
	hash(std::string(100, 'z'));

	for (uint64_t size : { 1ull, 2ull, 3ull, 5ull, 7ull, 10ull, 100ull, 360ull, 949ull,
		2147483648ull, 4294967295ull, 4294967296ull, 8589934592ull, 1099511627776ull })
		uniform<std::mt19937, size_t>("mt32", "u64", 42, 0, size - 1, 12);
	uniform<std::mt19937, size_t>("mt32", "u64", 7, 0, UINT64_MAX, 6);
	uniform<std::mt19937, uint32_t>("mt32", "u32", 42, 1, 100, 20);
	uniform<std::mt19937, uint32_t>("mt32", "u32", 42, 0, 0, 3);
	uniform<std::mt19937, uint32_t>("mt32", "u32", 42, 0, UINT32_MAX, 5);
	uniform<std::mt19937, uint32_t>("mt32", "u32", 1234, 1000, 9999, 10);
	uniform<std::mt19937, int32_t>("mt32", "i32", 42, -5, 5, 20);
	uniform<std::mt19937, int32_t>("mt32", "i32", 99, INT32_MIN, INT32_MAX, 5);
	uniform<std::mt19937, int64_t>("mt32", "i64", 99, -1000000000000ll, 1000000000000ll, 5);
	uniform<std::mt19937_64, uint64_t>("mt64", "u64", 42, 0, 9, 10);
	uniform<std::mt19937_64, uint64_t>("mt64", "u64", 42, 0, 1099511627775ull, 10);
	uniform<std::mt19937_64, uint64_t>("mt64", "u64", 42, 0, UINT64_MAX, 5);
	uniform<std::mt19937_64, int32_t>("mt64", "i32", 5, -3, 3, 10);

	for (size_t n : { 0, 1, 2, 3, 4, 10, 11, 64, 65, 360 })
		shuffle<std::mt19937>("mt32", 0x6BF5EC7u, n);
	shuffle<std::mt19937>("mt32", 42, 65535);
	shuffle<std::mt19937>("mt32", 42, 65536);
	shuffle<std::mt19937>("mt32", 42, 70000);
	shuffle<std::mt19937_64>("mt64", 42, 10);
	shuffle<std::mt19937_64>("mt64", 42, 1000);

	canonical<std::mt19937>("mt32", 42, 8);
	canonical<std::mt19937_64>("mt64", 42, 8);
	bernoulli(42, 0.3, 30);
	bernoulli(7, 0.995, 10);
	ureal(42, 1.5, 7.25, 8);
	ureal(3, -2.0, 2.0, 8);
	discrete(42, { 23, 23, 22, 22, 10, 0 }, 40);
	discrete(42, { 5 }, 5);
	discrete(42, {}, 3);
	discrete(9, { 1.0, 2.5, 0.5 }, 30);
	discrete(9, { 0.1, 0.2, 0.7 }, 30);

	hashpick("AoB4IUwO", "2026-11-07", 949, 10);
	hashpick("n9ZMPC0t", "20261107", 360, 10);
	hashpick("", "", 1, 3);

	for (size_t n : { 0, 1, 2, 3, 5, 15, 16, 17, 18, 31, 32, 33, 40, 100, 257, 1000 })
		for (int range : { 2, 7, 1000 })
			sortcase("sort", keysFrom(static_cast<uint32_t>(n * 31 + range), n, range, 0), false);
	for (int pattern : { 1, 2, 3 })
		for (size_t n : { 50, 200, 1000 })
			sortcase("sort", keysFrom(1, n, 13, pattern), false);
	for (size_t n : { 0, 1, 2, 5, 16, 17, 100, 333 })
		for (int range : { 3, 50 })
			sortcase("heapsort", keysFrom(static_cast<uint32_t>(n + range), n, range, 0), true);
	return 0;
}
