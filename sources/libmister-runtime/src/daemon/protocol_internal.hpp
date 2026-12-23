// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

#pragma once

#include <cstddef>
#include <cstdint>
#include <string>
#include <vector>

#include "daemon/json.hpp"
#include "daemon/protocol.hpp"

namespace mister {
namespace daemon {
namespace detail {

Error Invalid(const std::string& message);
const json::Value* Find(const json::Value& object, const char* name);
bool HasOnly(const json::Value& object, const char* const* names, std::size_t count, Error* error);
bool Path(const std::string& value);
bool PackageID(const std::string& value);
bool HexID32(const std::string& value);
bool IsValidGameSlug(const std::string& value);
bool StringMember(const json::Value& object, const char* name, const std::string** value, Error* error);
bool Generation(const json::Value* value, std::uint64_t* output);
bool BoundedInteger(const json::Value* value, std::int64_t minimum, std::int64_t maximum);

Error ReadROMLinks(const json::Value& value, CoreROMLinks* result);
Error ReadMenuRects(const json::Value& value, std::vector<MenuRect>* output);
Error ReadMenuList(const json::Value& value, MenuDraw* output);
Error ReadMenuSpans(const json::Value& value, std::vector<MenuSpan>* output);
Error ReadStaticComposition(const json::Value& root, const std::string& package_id, CoreCompositionRequest* result);
Error ReadPartsComposition(const json::Value& root, const std::string& package_id, CoreCompositionRequest* result);
Error ReadSlotComposition(const json::Value& root, const std::string& package_id, CoreCompositionRequest* result);
Error ReadSingleCompositionTuple(const json::Value& root, const std::string& package_id, CoreCompositionRequest* result);

Error ParsePartsCoreRequest(const json::Value& root, const std::string& operation, Request* parsed);
Error ParseComposedCoreRequest(const json::Value& root, const std::string& operation, Request* parsed);
Error ParseRomCoreRequest(const json::Value& root, const std::string& operation, Request* parsed);
Error ParseInitializedCoreRequest(const json::Value& root, const std::string& operation, Request* parsed);
Error ParseInspectOrLoadCoreRequest(const json::Value& root, const std::string& operation, Request* parsed);
Error ParseLibraryCoreOrDataRequest(const json::Value& root, const std::string& operation, Request* parsed);
Error ParseAtaDisk(const json::Value& root, const json::Value& disk, Request* parsed);
Error ParseDevelopmentRbfRequest(const json::Value& root, const std::string& operation, Request* parsed);

} // namespace detail
} // namespace daemon
} // namespace mister
