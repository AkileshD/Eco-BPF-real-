package symbol

import (
	"strconv"
	"strings"
	"testing"
)

func TestReadable(t *testing.T) {
	for name, want := range map[string]string{
		"_Z3foov":                                "foo",
		"_ZN4shop6BasketINS_5PriceELi20EE3sumEi": "shop::Basket::sum",
		"_ZN4shopL3taxEd":                        "shop::tax",
		"_ZNK4shop6Basket5totalEv":               "shop::Basket::total",
		"_ZN4shop6BasketC2ERKS0_":                "shop::Basket::Basket",
		"_ZN4shop6BasketD0Ev":                    "shop::Basket::~Basket",
		"_ZN4shop6BasketCI1NS_4ListEEi":          "shop::Basket::Basket",
		"_ZThn16_N4shop6Basket5printEv":          "shop::Basket::print",
		"_ZTv0_n24_N4shop6BasketD1Ev":            "shop::Basket::~Basket",
		"_ZN12_GLOBAL__N_15checkEv":              "(anonymous namespace)::check",
		"_ZZ4mainENKUlvE_clEv.isra.0":            "main::{lambda#1}::operator().isra.0",
		"_ZZN4shop3addEiPKcENKUliE0_clEi":        "shop::add::{lambda#2}::operator()",
		"_ZZN4shop3addEiEN5local3runE_0v":        "shop::add::local::run",
		"_ZN5shop25tableUt_4findEi":              "shop2::table::{unnamed#1}::find",
		"_ZNK4shop5PricecvdEv":                   "shop::Price::operator double",
		"_ZNK4shop5PricecvPKcEv":                 "shop::Price::operator char*",
		"_ZNK4shop5PricecvS0_Ev":                 "shop::Price::operator type",
		"_ZNK4shop5PricecvSt6vectorIiSaIiEEEv":   "shop::Price::operator vector",
		"_ZN4shoplsERSoRKNS_5PriceE":             "shop::operator<<",
		"_ZN4shop5TableixEm":                     "shop::Table::operator[]",
		"_ZN4shopli3_msEy":                       `shop::operator""_ms`,
		"_Znwm":                                  "operator new",
		"_ZdaPv":                                 "operator delete[]",
		"_ZNSs6appendEPKc":                       "std::string::append",
		"_ZNSsC1ERKSs":                           "std::string::string",
		"_ZNSolsEi":                              "std::ostream::operator<<",
		"_ZNKSt8ios_base7failureB5cxx114whatEv":  "std::ios_base::failure::what",
		"_ZSt16__introsort_loopIPilZ4mainEUlT_T0_E_EvS1_S1_S2_T1_":                    "std::__introsort_loop",
		"_ZNSt7__cxx1112basic_stringIcSt11char_traitsIcESaIcEE10_M_replaceEmmPKcm":    "std::__cxx11::basic_string::_M_replace",
		"_ZNSt6thread11_State_implINS_8_InvokerISt5tupleIJZ4mainEUlvE_EEEEE6_M_runEv": "std::thread::_State_impl::_M_run",
		"_ZNSt17_Function_handlerIFviEZ4mainEUliE_E9_M_invokeERKSt9_Any_dataOi":       "std::_Function_handler::_M_invoke",
		"_ZN4shop5applyIL_ZNS_4lessEiiEEEvPi":                                         "shop::apply",
		"_ZN4shop4fillILNS_4KindE2ELb1ELin5EA8_KcM6BasketFivREDnTnjLj3EEEvv":          "shop::fill",

		// Rust with C++'s rules
		"_ZN4core3fmt9Formatter3pad17h0123456789abcdefE":                                                   "core::fmt::Formatter::pad",
		"_ZN66_$LT$alloc..vec..Vec$LT$T$GT$$u20$as$u20$core..ops..drop..Drop$GT$4drop17h0123456789abcdefE": "<alloc::vec::Vec<T> as core::ops::drop::Drop>::drop",
		"_ZN4core5slice29_$LT$impl$u20$$u5b$T$u5d$$GT$4iter17hfedcba9876543210E.4442":                      "core::slice::<impl [T]>::iter",
		"_ZN3std2rt10lang_start28_$u7b$$u7b$closure$u7d$$u7d$17h0123456789abcdefE.cold":                    "std::rt::lang_start::{{closure}}.cold",
		"_ZN16DiagnosticClient17handleDiagnosticsEv":                                                       "DiagnosticClient::handleDiagnostics", // as long as Rust's number

		// neither, or with a rule that isn't here
		"main": "", "main.main": "", "_Z": "", "_ZL": "", "_ZN": "", "_ZNE": "", "_ZN4shop": "", "_Z9shop": "", "_Z0": "", "_ZTV4shop": "", "_ZTWN4shop1xE": "", "_ZGVdN4v_sin_avx2": "",
		"_Z99999999999999999999shop": "", "_ZTh": "", "_ZTv_": "", "_ZZ": "", "_ZN4shopC": "", "_ZN4shopcvS": "", "_ZN4shopcvT": "", "_ZN4shopUl": "", "_ZN4shopE_": "shop",
		"_ZN4shop4sortIXadL_ZNS_4lessEiiEEEEvPi": "",
	} {
		if got, ok := readable(name); got != want || ok != (want != "") {
			t.Errorf("%s: %q %v, want %q", name, got, ok, want)
		}
	}
	if got := shortName("_ZN4shop5TableixEm"); got != "shop::Table::operator[]" {
		t.Errorf("with the steps for Go's names: %q", got)
	}
}

// The names are from a program with version 1.100 of the compiler. c++filt says the same about
// them, with all types.
func TestReadableRust(t *testing.T) {
	const core, alloc, std, shop = "CsiNekjdl96nZ_4core", "Cs5SeityxpVkl_5alloc", "Cs6dJFaLZZr4u_3std", "Cs40YjoElgK2D_4shop"
	for name, want := range map[string]string{
		"_RNv" + shop + "4main":                                                                       "shop::main",
		"_RINvNt" + shop + "4shop4eachNCNvB4_4mains2_0EB4_":                                           "shop::shop::each",
		"_RINvNt" + shop + "4shop9with_wordKc78_Kb1_Kan3_EB4_":                                        "shop::shop::with_word",
		"_RNvMs_Nt" + shop + "4shopINtB4_6BasketNtB4_5PriceKj14_E3sumB6_":                             "shop::shop::Basket::sum",
		"_RNCNvNt" + shop + "4shop5later0B5_":                                                         "shop::shop::later::{closure#0}",
		"_RNCNCNv" + shop + "4mains2_00B5_.cold":                                                      "shop::main::{closure#4}::{closure#0}.cold",
		"_RNvXs_Nt" + shop + "4shopNtB4_5PriceNtB4_5Taxed3tax":                                        "<shop::shop::Price as shop::shop::Taxed>::tax",
		"_RNvXs0_Nt" + shop + "4shopSNtB5_5PriceNtB5_5Taxed3tax":                                      "<[shop::shop::Price] as shop::shop::Taxed>::tax",
		"_RNvXs1_Nt" + shop + "4shopTNtB5_5PricehENtB5_5Taxed3tax":                                    "<(shop::shop::Price, u8) as shop::shop::Taxed>::tax",
		"_RNvXs2_Nt" + shop + "4shopQNtB5_5PriceNtB5_5Taxed3tax":                                      "<&mut shop::shop::Price as shop::shop::Taxed>::tax",
		"_RNvXs3_Nt" + shop + "4shopFhEtNtB5_5Taxed3tax":                                              "<fn(u8) -> u16 as shop::shop::Taxed>::tax",
		"_RNvXs4_Nt" + shop + "4shopDNtNt" + core + "3fmt5DebugNtNtBA_6marker4SendEL_NtB5_5Taxed3tax": "<dyn core::fmt::Debug + core::marker::Send as shop::shop::Taxed>::tax",
		"_RNvXs5_Nt" + shop + "4shopAhj4_NtB5_5Taxed3tax":                                             "<[u8; 4] as shop::shop::Taxed>::tax",
		"_RNvXs6_Nt" + shop + "4shopPhNtB5_5Taxed3tax":                                                "<*const u8 as shop::shop::Taxed>::tax",
		"_RNvYNtNt" + shop + "4shop5PriceNtB4_5Taxed5twiceB6_":                                        "shop::shop::Taxed::twice", // the same for all types

		// Rust's library has these for all types that a program can have, and is not the program's own code.
		"_RINvMNt" + alloc + "5sliceSNtNt" + shop + "4shop5Price7sort_byNCNvBA_4mains1_0EBA_":                          "<[_]>::sort_by",
		"_RNvXs1a_Nt" + core + "3fmtRNtNt" + shop + "4shop5PriceNtB6_5Debug3fmtBA_":                                    "<&_ as core::fmt::Debug>::fmt",
		"_RNvXs1a_Nt" + core + "3fmtRNtNt" + alloc + "6string6StringNtB6_5Debug3fmt" + shop:                            "<&alloc::string::String as core::fmt::Debug>::fmt",
		"_RINvMNt" + core + "3stre5parsejE" + shop:                                                                     "<str>::parse",
		"_RNSNvYNCINvNt" + std + "2rt10lang_startuE0INtNtNt" + core + "3ops8function6FnOnceuE9call_once6vtable" + shop: "core::ops::function::FnOnce::call_once::{shim:vtable#0}",
		"_RNvNvNvMNtNt" + std + "4hash6randomNtB6_11RandomState3new4KEYS23___rust_std_internal_val.4442":               "std::hash::random::RandomState::new::KEYS::__rust_std_internal_val",

		"_R": "", "_RNv": "", "_RC": "", "_RC1": "", "_RC4shop": "shop", "_RC5shop": "", "_RC4shopx": "", "_RNvC4shopB_4main": "", "_RNvB9_4main": "", "_RINvC1a1bE": "a::b", "_RINvC1a1b": "",
		"_RNvMC1aB_1b": "", "_Read": "", "_RNvC99999999999999999999shop4main": "", "_RNvCszzzzzzzzzzzzzzzzzzzzzzzz_4shop4main": "shop::main", "_RNvMC1aAhp1b": "<[u8; _]>::b", "_RC00": "",
	} {
		if got, ok := readable(name); got != want || ok != (want != "") {
			t.Errorf("%s: %q %v, want %q", name, got, ok, want)
		}
	}
	if got := shortName("_RNv" + shop + "4main.llvm.16674206910131459455.cold"); got != "shop::main.cold" {
		t.Errorf("with the number of a build: %q", got)
	}
}

// Names come from files that anybody can write, so no name may take long.
func TestReadableDeep(t *testing.T) {
	for _, s := range []string{"P", "N1a", "I", "Z", "F", "ZN1aIN1aI", "M", "J", "L", "UlN1a", "cv"} {
		readable("_ZN1aI" + strings.Repeat(s, 1<<20)) // must come back
		readable("_Z" + strings.Repeat(s, 1<<20))
	}
	for _, s := range []string{"R", "S", "T", "Nv", "Y", "X", "I", "F", "Dp", "MC1a", "B_", "Kj", "V", "INvC1a1b"} {
		readable("_RINvC1a1b" + strings.Repeat(s, 1<<20))
		readable("_RNvMC1a" + strings.Repeat(s, 1<<20))
	}
	// Each pair of types is the one before, two times: 2 to the power of 1000 types.
	name, before := "NvMC1aTTC1bC1cE", "7"
	for range 1000 {
		at := len(name)
		name += "TB" + before + "_B" + before + "_E"
		before = strconv.FormatInt(int64(at-1), 36) // of these, 36 are the same as in Rust's numbers
	}
	if got, ok := readable("_R" + name + "E1d"); ok {
		t.Errorf("a name that is longer than all memory: %d bytes", len(got))
	}
}

func FuzzReadable(f *testing.F) {
	f.Add("_ZZN4shop3addEiPKcENKUliE0_clEi")
	f.Add("_ZNSt17_Function_handlerIFviEZ4mainEUliE_E9_M_invokeERKSt9_Any_dataOi")
	f.Add("_RNvXs4_NtC4shop4shopDNtNtC4core3fmt5DebugNtNtBx_6marker4SendEL_NtB5_5Taxed3tax")
	f.Add("_RINvNtC4shop4shop9with_wordKc78_Kb1_Kan3_FTPhAej4_EETB6_B4_EE")
	f.Fuzz(func(t *testing.T, name string) {
		if s, ok := readable(name); ok && len(s) > 10*len(name)+100 {
			t.Errorf("%q became %d bytes", name, len(s))
		}
	})
}
