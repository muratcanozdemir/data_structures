"""Geohash encoding."""

BASE32 = "0123456789bcdefghjkmnpqrstuvwxyz"


def geohash(latitude, longitude, precision=5):
    """Encode a coordinate as a geohash string of `precision` characters."""
    if not -90 <= latitude <= 90:
        raise ValueError("latitude must be between -90 and 90")
    if not -180 <= longitude <= 180:
        raise ValueError("longitude must be between -180 and 180")
    if precision < 1:
        raise ValueError("precision must be at least 1")

    lat_range = [-90.0, 90.0]
    lon_range = [-180.0, 180.0]
    result = []
    use_longitude = True  # bits alternate, starting with longitude
    char, bits = 0, 0

    while len(result) < precision:
        value, interval = (
            (longitude, lon_range) if use_longitude else (latitude, lat_range)
        )
        mid = (interval[0] + interval[1]) / 2
        char <<= 1
        if value >= mid:  # a point on the boundary belongs to the upper cell
            char |= 1
            interval[0] = mid
        else:
            interval[1] = mid

        use_longitude = not use_longitude
        bits += 1
        if bits == 5:  # 5 bits make one base32 character
            result.append(BASE32[char])
            char, bits = 0, 0

    return "".join(result)
